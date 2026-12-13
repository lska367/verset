package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/lska367/verset/internal/auth"
	"github.com/lska367/verset/internal/config"
	"github.com/lska367/verset/internal/context/repomap"
	"github.com/lska367/verset/internal/domain"
	"github.com/lska367/verset/internal/events"
	"github.com/lska367/verset/internal/hitl"
	"github.com/lska367/verset/internal/vcs/jjengine"
	"github.com/lska367/verset/internal/vcs/mirror"
	"github.com/lska367/verset/internal/verify"
)

// WebhookConfig configures upstream forge webhook signature verification.
type WebhookConfig struct {
	// GlobalSecretRef supports "env:VAR_NAME" or literal secret in test harnesses.
	GlobalSecretRef string
	// ProviderSecretRefs overrides per provider ("github", "gitlab", "forgejo", "gitea").
	ProviderSecretRefs map[string]string
	// RepoSecretResolver resolves an optional repo-specific webhook secret ref or value.
	RepoSecretResolver func(ctx context.Context, provider, repoSlug string) (string, error)
	// GetenvFunc overrides os.Getenv when resolving env:VAR_NAME secrets.
	GetenvFunc func(string) string
}

// Dependencies holds the collaborators required by the Verset REST API v1 Router.
// All fields added after Phase 1 are optional and auto-discovered from Store/Verify/Config
// where possible so existing callers remain 100% backwards-compatible.
type Dependencies struct {
	Config   *config.Config
	Store    domain.Store
	Blobs    domain.BlobStore
	Engine   jjengine.Engine
	Tokens   *auth.TokenService
	HITL     *hitl.Service
	Verify   *verify.Orchestrator
	Mirror   *mirror.Syncer
	Sessions auth.HumanSessionAuthenticator
	Webhook  WebhookConfig
	Clock    func() time.Time

	// Optional Phase 2/3 collaborators (auto-discovered/instantiated when omitted):
	SessionService       *auth.SessionService
	Events               *events.Service
	RepoMap              *repomap.Service
	AttestationSigner    *verify.AttestationSigner
	Metrics              *MetricsRegistry
	SSEHeartbeatInterval time.Duration
}

// Router implements Verset's REST API v1, OTLP HTTP/JSON collector bridge,
// Prometheus /metrics, OpenAPI 3.1 spec, SSE stream, and upstream webhooks.
type Router struct {
	cfg               *config.Config
	store             domain.Store
	blobs             domain.BlobStore
	engine            jjengine.Engine
	tokens            *auth.TokenService
	hitl              *hitl.Service
	verify            *verify.Orchestrator
	mirror            *mirror.Syncer
	sessions          auth.HumanSessionAuthenticator
	sessionSvc        *auth.SessionService
	events            *events.Service
	repoMap           *repomap.Service
	attestationSigner *verify.AttestationSigner
	metrics           *MetricsRegistry
	sseHeartbeat      time.Duration
	webhook           WebhookConfig
	nowFn             func() time.Time
	idempotency       *IdempotencyStore
	handler           http.Handler

	// Auto-discovered optional extended store interfaces
	userAdmin      domain.UserAdminStore
	sessionStore   domain.SessionStore
	agentAdmin     domain.AgentAdminStore
	orgStore       domain.OrganizationStore
	teamStore      domain.TeamStore
	repoAccess     domain.RepoAccessStore
	repoAdmin      domain.RepositoryAdminStore
	quotaStore     domain.QuotaStore
	changeWorkflow domain.ChangeWorkflowStore
	releaseStore   domain.ReleaseStore
	webhookStore   domain.WebhookStore
	notifStore     domain.NotificationStore
	idemStore      domain.IdempotencyStore
	memoryStore    domain.RepoMemoryStore
	globalAudit    domain.GlobalAuditStore
	platformStore  domain.PlatformQueryStore

	// repoBlobs records recent (repoID, sha256) associations for trajectory/release/attestation blobs
	// so GET .../blobs/{sha256} remains strictly repo-scoped.
	blobIndexMu sync.RWMutex
	repoBlobs   map[string]map[string]struct{}
}

// jjStackRebaserAdapter adapts *jjengine.Service.RebaseStackOntoTrunk to hitl.StackRebaser.
type jjStackRebaserAdapter struct {
	svc *jjengine.Service
}

// NewJJStackRebaser wraps a *jjengine.Service as a hitl.StackRebaser.
func NewJJStackRebaser(svc *jjengine.Service) hitl.StackRebaser {
	if svc == nil {
		return nil
	}
	return jjStackRebaserAdapter{svc: svc}
}

func (a jjStackRebaserAdapter) RebaseStackOntoTrunk(ctx context.Context, repoPath, trunkBranch string, orderedChangeIDs []string) (*hitl.StackRebaseOutcome, error) {
	target := strings.TrimSpace(repoPath)
	if strings.HasPrefix(target, "repos/") {
		target = strings.TrimPrefix(target, "repos/")
	}
	res, err := a.svc.RebaseStackOntoTrunk(ctx, target, trunkBranch, orderedChangeIDs)
	if err != nil {
		return nil, err
	}
	out := &hitl.StackRebaseOutcome{
		NewBaseCommitSHA: res.TrunkHeadSHA,
		JJOpID:           res.JJOpID,
		Changes:          make([]hitl.RebasedChangeResult, 0, len(res.Changes)),
	}
	for _, ch := range res.Changes {
		out.Changes = append(out.Changes, hitl.RebasedChangeResult{
			JJChangeID:    ch.JJChangeID,
			NewCommitSHA:  ch.NewCommitSHA,
			NewTreeSHA:    ch.NewTreeSHA,
			ParentSHAs:    ch.ParentSHAs,
			HasConflicts:  ch.HasConflicts,
			ConflictFiles: ch.ConflictFiles,
			ChangedFiles:  ch.ChangedFiles,
		})
	}
	return out, nil
}

// NewRouter constructs a configured API Router with all /api/v1 and /metrics routes mounted.
func NewRouter(deps Dependencies) (*Router, error) {
	if deps.Store == nil {
		return nil, errors.New("api: store dependency is required")
	}
	if deps.Engine == nil {
		return nil, errors.New("api: jjengine dependency is required")
	}

	nowFn := deps.Clock
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}

	userAdmin, _ := deps.Store.(domain.UserAdminStore)
	sessionStore, _ := deps.Store.(domain.SessionStore)
	agentAdmin, _ := deps.Store.(domain.AgentAdminStore)
	orgStore, _ := deps.Store.(domain.OrganizationStore)
	teamStore, _ := deps.Store.(domain.TeamStore)
	repoAccess, _ := deps.Store.(domain.RepoAccessStore)
	repoAdmin, _ := deps.Store.(domain.RepositoryAdminStore)
	quotaStore, _ := deps.Store.(domain.QuotaStore)
	changeWorkflow, _ := deps.Store.(domain.ChangeWorkflowStore)
	releaseStore, _ := deps.Store.(domain.ReleaseStore)
	webhookStore, _ := deps.Store.(domain.WebhookStore)
	notifStore, _ := deps.Store.(domain.NotificationStore)
	idemDB, _ := deps.Store.(domain.IdempotencyStore)
	memoryStore, _ := deps.Store.(domain.RepoMemoryStore)
	globalAudit, _ := deps.Store.(domain.GlobalAuditStore)
	platformStore, _ := deps.Store.(domain.PlatformQueryStore)

	tokens := deps.Tokens
	if tokens == nil {
		tokens = auth.NewTokenService(auth.Dependencies{
			Users:         deps.Store,
			Agents:        deps.Store,
			Tokens:        deps.Store,
			Repos:         deps.Store,
			Intents:       deps.Store,
			Changes:       deps.Store,
			Reviews:       deps.Store,
			Runs:          deps.Store,
			Verifications: deps.Store,
			Audits:        deps.Store,
			Quotas:        quotaStore,
			Clock:         nowFn,
		})
	}

	// Wire SessionService cleanly while keeping custom HumanSessionAuthenticator mocks working.
	sessionSvc := deps.SessionService
	sessions := deps.Sessions
	if sessionSvc == nil && sessions != nil {
		if ss, ok := sessions.(*auth.SessionService); ok {
			sessionSvc = ss
		}
	}
	if sessionSvc == nil && sessionStore != nil {
		ttl := auth.DefaultSessionTTL
		if deps.Config != nil && deps.Config.SessionTTLSec > 0 {
			ttl = time.Duration(deps.Config.SessionTTLSec) * time.Second
		}
		sessionSvc = auth.NewSessionService(sessionStore, deps.Store, deps.Store, auth.SessionServiceConfig{
			TTL:   ttl,
			Clock: nowFn,
		})
	}
	if sessions == nil && sessionSvc != nil {
		sessions = sessionSvc
	}

	// Wire Events service (SSE broker + notifications + outbound webhook dispatcher).
	eventsSvc := deps.Events
	if eventsSvc == nil && (notifStore != nil || webhookStore != nil) {
		var disp *events.Dispatcher
		if webhookStore != nil {
			disp = events.NewDispatcher(webhookStore, events.WithClock(nowFn))
		}
		eventsSvc = events.NewService(notifStore, events.NewBroker(), disp, events.WithServiceClock(nowFn))
	}

	blobs := deps.Blobs
	verifyOrch := deps.Verify
	attSigner := deps.AttestationSigner
	if attSigner == nil && verifyOrch != nil {
		attSigner = verifyOrch.AttestationSigner()
	}
	if verifyOrch == nil && blobs != nil {
		var vOpts []verify.OrchestratorOption
		vOpts = append(vOpts, verify.WithTokenService(tokens), verify.WithClock(nowFn))
		if attSigner != nil {
			vOpts = append(vOpts, verify.WithAttestationSigner(attSigner))
		}
		if quotaStore != nil {
			vOpts = append(vOpts, verify.WithQuotaStore(quotaStore))
		}
		verifyOrch = verify.NewOrchestrator(
			deps.Config,
			deps.Store,
			blobs,
			deps.Engine,
			nil,
			vOpts...,
		)
		if attSigner == nil {
			attSigner = verifyOrch.AttestationSigner()
		}
	}

	hitlSvc := deps.HITL
	if hitlSvc == nil {
		hDeps := hitl.Dependencies{
			Store:  deps.Store,
			Auth:   tokens,
			Engine: deps.Engine,
			Clock:  nowFn,
			Blobs:  blobs,
			Events: eventsSvc,
		}
		if jjSvc, ok := deps.Engine.(*jjengine.Service); ok {
			hDeps.StackRebaser = NewJJStackRebaser(jjSvc)
			hDeps.CodeOwners = jjSvc
			hDeps.RepoPathResolver = func(r *domain.Repository) string {
				if r == nil {
					return ""
				}
				return r.ID
			}
		}
		if attSigner != nil {
			sRef := attSigner
			hDeps.AttestationVerifier = hitl.AttestationVerifierFunc(func(env []byte) error {
				_, vErr := sRef.VerifyDSSE(env)
				return vErr
			})
		}
		var err error
		hitlSvc, err = hitl.NewService(hDeps)
		if err != nil {
			return nil, err
		}
	}

	mirrorSyncer := deps.Mirror
	if mirrorSyncer == nil && deps.Config != nil {
		mirrorSyncer = mirror.NewSyncer(deps.Config, deps.Store, deps.Engine)
	}

	repoMapSvc := deps.RepoMap
	if repoMapSvc == nil && deps.Config != nil {
		repoMapSvc = repomap.NewService(deps.Config, deps.Store, blobs)
	}

	metricsReg := deps.Metrics
	if metricsReg == nil {
		metricsReg = NewMetricsRegistry()
	}

	sseHB := deps.SSEHeartbeatInterval
	if sseHB <= 0 {
		sseHB = 20 * time.Second
	}

	if deps.Webhook.GetenvFunc == nil {
		deps.Webhook.GetenvFunc = os.Getenv
	}

	rt := &Router{
		cfg:               deps.Config,
		store:             deps.Store,
		blobs:             blobs,
		engine:            deps.Engine,
		tokens:            tokens,
		hitl:              hitlSvc,
		verify:            verifyOrch,
		mirror:            mirrorSyncer,
		sessions:          sessions,
		sessionSvc:        sessionSvc,
		events:            eventsSvc,
		repoMap:           repoMapSvc,
		attestationSigner: attSigner,
		metrics:           metricsReg,
		sseHeartbeat:      sseHB,
		webhook:           deps.Webhook,
		nowFn:             nowFn,
		idempotency:       NewPersistentIdempotencyStore(idemDB, defaultIdempotencyMaxKeys, defaultIdempotencyTTL, nowFn),
		userAdmin:         userAdmin,
		sessionStore:      sessionStore,
		agentAdmin:        agentAdmin,
		orgStore:          orgStore,
		teamStore:         teamStore,
		repoAccess:        repoAccess,
		repoAdmin:         repoAdmin,
		quotaStore:        quotaStore,
		changeWorkflow:    changeWorkflow,
		releaseStore:      releaseStore,
		webhookStore:      webhookStore,
		notifStore:        notifStore,
		idemStore:         idemDB,
		memoryStore:       memoryStore,
		globalAudit:       globalAudit,
		platformStore:     platformStore,
		repoBlobs:         make(map[string]map[string]struct{}),
	}

	root := chi.NewRouter()
	root.Use(requestIDMiddleware)
	rt.Mount(root)
	rt.handler = root
	return rt, nil
}

// ServeHTTP delegates incoming HTTP requests to the mounted API router.
func (s *Router) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.handler.ServeHTTP(w, r)
}

// Metrics returns the Router's Prometheus MetricsRegistry.
func (s *Router) Metrics() *MetricsRegistry {
	return s.metrics
}

func (s *Router) getAttestationSigner() *verify.AttestationSigner {
	if s.attestationSigner != nil {
		return s.attestationSigner
	}
	if s.verify != nil {
		if sg := s.verify.AttestationSigner(); sg != nil {
			return sg
		}
	}
	return nil
}

// Mount attaches /metrics and the full /api/v1 route tree onto an existing chi.Router.
func (s *Router) Mount(r chi.Router) {
	// Top-level Prometheus metrics exposition outside /api/v1
	r.With(requestIDMiddleware, s.metricsMiddleware).Get("/metrics", s.handleMetrics)

	r.Route("/api/v1", func(apiR chi.Router) {
		apiR.Use(requestIDMiddleware)
		apiR.Use(s.metricsMiddleware)

		// Unauthenticated endpoints
		apiR.Get("/healthz", s.handleHealthz)
		apiR.Get("/metrics", s.handleMetrics)
		apiR.Get("/openapi.json", s.handleOpenAPISpec)
		apiR.Post("/webhooks/upstream/{provider}", s.handleUpstreamWebhook)

		// Browser Session Auth (Cookie + CSRF)
		apiR.Post("/auth/login", s.handleAuthLogin)
		apiR.Post("/auth/logout", s.handleAuthLogout)
		apiR.With(s.requireAuth(true)).Get("/auth/session", s.handleAuthSession)

		// Human Users, Passwords, SSH Keys & PATs
		apiR.With(s.requireAuth(true)).Get("/users", s.handleListUsers)
		apiR.With(s.requireAuth(true), s.requireGlobalAdmin, s.idempotencyMiddleware).Post("/users", s.handleCreateUser)
		apiR.With(s.requireAuth(true)).Get("/users/{user_id}", s.handleGetUser)
		apiR.With(s.requireAuth(true)).Get("/users/{user_id}/profile", s.handleGetUserProfile)
		apiR.With(s.requireAuth(true)).Patch("/users/{user_id}", s.handlePatchUser)
		apiR.With(s.requireAuth(true), s.requireGlobalAdmin).Delete("/users/{user_id}", s.handleDeleteUser)
		apiR.With(s.requireAuth(true)).Put("/users/{user_id}/password", s.handleUpdateUserPassword)

		apiR.With(s.requireAuth(true)).Get("/me/ssh-keys", s.handleListMySSHKeys)
		apiR.With(s.requireAuth(true), s.idempotencyMiddleware).Post("/me/ssh-keys", s.handleAddMySSHKey)
		apiR.With(s.requireAuth(true)).Delete("/me/ssh-keys", s.handleDeleteMySSHKey)
		apiR.With(s.requireAuth(true)).Delete("/me/ssh-keys/{key_id}", s.handleDeleteMySSHKey)

		apiR.With(s.requireAuth(true)).Get("/users/{user_id}/ssh-keys", s.handleListUserSSHKeys)
		apiR.With(s.requireAuth(true), s.idempotencyMiddleware).Post("/users/{user_id}/ssh-keys", s.handleAddUserSSHKey)
		apiR.With(s.requireAuth(true)).Delete("/users/{user_id}/ssh-keys", s.handleDeleteUserSSHKey)
		apiR.With(s.requireAuth(true)).Delete("/users/{user_id}/ssh-keys/{key_id}", s.handleDeleteUserSSHKey)

		apiR.With(s.requireAuth(true)).Get("/tokens/pat", s.handleListUserPATs)
		apiR.With(s.requireAuth(true), s.idempotencyMiddleware).Post("/tokens/pat", s.handleMintUserPAT)
		apiR.With(s.requireAuth(true)).Delete("/tokens/pat/{token_id}", s.handleRevokeUserPAT)

		// Organizations & Teams (Human-Only)
		apiR.With(s.requireAuth(true)).Get("/orgs", s.handleListOrgs)
		apiR.With(s.requireAuth(true), s.idempotencyMiddleware).Post("/orgs", s.handleCreateOrg)
		apiR.Route("/orgs/{org}", func(orgR chi.Router) {
			orgR.Use(s.requireAuth(true))
			orgR.Get("/", s.handleGetOrg)
			orgR.Patch("/", s.handlePatchOrg)
			orgR.Delete("/", s.handleDeleteOrg)
			orgR.Get("/repositories", s.handleListOrgRepositories)

			orgR.Get("/members", s.handleListOrgMembers)
			orgR.Put("/members", s.handleUpsertOrgMember)
			orgR.Put("/members/{user_id}", s.handleUpsertOrgMember)
			orgR.Delete("/members/{user_id}", s.handleRemoveOrgMember)

			orgR.Get("/teams", s.handleListOrgTeams)
			orgR.With(s.idempotencyMiddleware).Post("/teams", s.handleCreateOrgTeam)
			orgR.Get("/teams/{team}", s.handleGetOrgTeam)
			orgR.Patch("/teams/{team}", s.handlePatchOrgTeam)
			orgR.Delete("/teams/{team}", s.handleDeleteOrgTeam)

			orgR.Get("/teams/{team}/members", s.handleListTeamMembers)
			orgR.Put("/teams/{team}/members", s.handleUpsertTeamMember)
			orgR.Put("/teams/{team}/members/{user_id}", s.handleUpsertTeamMember)
			orgR.Delete("/teams/{team}/members/{user_id}", s.handleRemoveTeamMember)
		})

		// Global Platform Search & Coding Agent Mission Control
		apiR.With(s.requireAuth(false)).Get("/search", s.handleGlobalSearch)
		apiR.With(s.requireAuth(true)).Get("/mission-control", s.handleMissionControl)

		// Notifications, SSE Stream & Global Audit Ledger
		apiR.With(s.requireAuth(true)).Get("/notifications", s.handleListNotifications)
		apiR.With(s.requireAuth(true)).Post("/notifications/read-all", s.handleMarkAllNotificationsRead)
		apiR.With(s.requireAuth(true)).Post("/notifications/{notification_id}/read", s.handleMarkNotificationRead)
		apiR.With(s.requireAuth(true)).Get("/events/stream", s.handleEventsStream)
		apiR.With(s.requireAuth(true), s.requireGlobalAdmin).Get("/audit-events", s.handleListGlobalAuditEvents)

		// OTLP/HTTP JSON Collector Bridge (Bearer vsc_ or vsp_)
		apiR.With(s.requireAuth(false), s.idempotencyMiddleware).Post("/otel/v1/traces", s.handleOTLPTraces)

		// Alias route matching internal/verify/webhook.go callback_url format
		apiR.With(s.idempotencyMiddleware).Post("/verification-bundles/{bundle_id}/ingest", s.handleIngestVerificationBundleByID)

		// Top-level Agents & Repositories
		apiR.With(s.requireAuth(true), s.idempotencyMiddleware).Post("/agents", s.handleCreateAgent)
		apiR.With(s.requireAuth(false)).Get("/agents", s.handleListAgents)
		apiR.With(s.requireAuth(true)).Patch("/agents/{agent_id}", s.handlePatchAgent)

		apiR.With(s.requireAuth(true), s.idempotencyMiddleware).Post("/repositories", s.handleCreateRepository)
		apiR.With(s.requireAuth(false)).Get("/repositories", s.handleListRepositories)

		// Repository-scoped endpoints (single-repo vsc_ & airtight RBAC enforcement + idempotency on POST)
		apiR.Route("/repositories/{owner}/{repo}", func(repoR chi.Router) {
			// External callback or bearer auth for CI verification ingestion must peek repo cleanly first
			repoR.With(s.idempotencyMiddleware).Post("/verifications/bundles", s.handleIngestVerificationBundle)

			repoR.Group(func(authed chi.Router) {
				authed.Use(s.resolveRepoAndAuth(false))
				authed.Use(s.idempotencyMiddleware)

				authed.Get("/", s.handleGetRepository)
				authed.With(s.requireAuth(true)).Patch("/", s.handlePatchRepository)
				authed.With(s.requireAuth(true)).Delete("/", s.handleDeleteRepository)
				authed.With(s.requireAuth(true)).Put("/mirror", s.handleUpdateMirror)
				authed.With(s.requireAuth(true)).Post("/mirror/sync", s.handleSyncMirror)
				authed.With(s.requireAuth(true)).Post("/mirror/push", s.handlePushMirror)

				// Repository Collaborators & Teams (Human-Only)
				authed.With(s.requireAuth(true)).Get("/collaborators", s.handleListRepoCollaborators)
				authed.With(s.requireAuth(true)).Put("/collaborators", s.handleUpsertRepoCollaborator)
				authed.With(s.requireAuth(true)).Put("/collaborators/{user_id}", s.handleUpsertRepoCollaborator)
				authed.With(s.requireAuth(true)).Delete("/collaborators/{user_id}", s.handleRemoveRepoCollaborator)

				authed.With(s.requireAuth(true)).Get("/teams", s.handleListRepoTeams)
				authed.With(s.requireAuth(true)).Put("/teams", s.handleUpsertRepoTeam)
				authed.With(s.requireAuth(true)).Put("/teams/{team_id}", s.handleUpsertRepoTeam)
				authed.With(s.requireAuth(true)).Delete("/teams/{team_id}", s.handleRemoveRepoTeam)

				// Capability Tokens (Human-Only)
				authed.With(s.requireAuth(true)).Post("/tokens", s.handleMintToken)
				authed.With(s.requireAuth(true)).Get("/tokens", s.handleListTokens)
				authed.With(s.requireAuth(true)).Delete("/tokens/{token_id}", s.handleRevokeToken)
				authed.With(s.requireAuth(true)).Post("/tokens/{token_id}/untaint", s.handleUntaintToken)

				// Intents & HITL-1 Plan Gate
				authed.Post("/intents", s.handleCreateIntent)
				authed.Get("/intents", s.handleListIntents)
				authed.Get("/intents/{intent_id}", s.handleGetIntent)
				authed.Get("/intents/{intent_id}/compare-stacks", s.handleCompareIntentStacks)
				authed.Post("/intents/{intent_id}/plan", s.handleProposePlan)
				authed.With(s.requireAuth(true)).Post("/intents/{intent_id}/plan/decision", s.handlePlanDecision)

				// ChangeStacks, Changes, Diffs, Comments, Reviews, Lifecycle & Merge
				authed.Get("/stacks", s.handleListStacks)
				authed.Get("/stacks/{stack_id}", s.handleGetStack)
				authed.With(s.requireAuth(true)).Post("/stacks/{stack_id}/merge", s.handleMergeStack)
				authed.With(s.requireAuth(true)).Post("/stacks/{stack_id}/close", s.handleCloseStack)
				authed.With(s.requireAuth(true)).Post("/stacks/{stack_id}/reopen", s.handleReopenStack)
				authed.With(s.requireAuth(true)).Post("/stacks/{stack_id}/rebase", s.handleRebaseStack)
				authed.With(s.requireAuth(true)).Post("/stacks/{stack_id}/select", s.handleSelectBestOfNStack)

				authed.Get("/changes/{jj_change_id}/diff", s.handleGetChangeDiff)
				authed.Get("/changes/{jj_change_id}/comments", s.handleListComments)
				authed.Post("/changes/{jj_change_id}/comments", s.handleCreateComment)
				authed.With(s.requireAuth(true)).Post("/changes/{jj_change_id}/comments/{comment_id}/resolve", s.handleResolveComment)
				authed.With(s.requireAuth(true)).Post("/changes/{jj_change_id}/comments/{comment_id}/apply-suggestion", s.handleApplySuggestedChange)
				authed.With(s.requireAuth(true)).Post("/comments/{comment_id}/apply-suggestion", s.handleApplySuggestedChange)
				authed.Get("/changes/{jj_change_id}/reviews", s.handleListReviews)
				authed.Post("/changes/{jj_change_id}/reviews", s.handleSubmitReview)

				// AgentRuns, Verifications, Attestations & Blobs
				authed.Post("/agent-runs", s.handleCreateAgentRun)
				authed.Get("/runs", s.handleListRepoAgentRuns)
				authed.Get("/changes/{jj_change_id}/agent-runs", s.handleListChangeAgentRuns)

				authed.Post("/verifications/trigger", s.handleTriggerVerification)
				authed.Get("/verifications", s.handleListVerifications)
				authed.Get("/verifications/{bundle_id}", s.handleGetVerificationBundle)
				authed.Get("/verifications/{bundle_id}/attestation", s.handleGetVerificationAttestation)
				authed.Post("/verifications/{bundle_id}/attestation/verify", s.handleVerifyVerificationAttestation)

				authed.Get("/blobs/{sha256}", s.handleGetBlob)

				// Code Browser, Refs, Blame, Compare, Archive, CODEOWNERS, AGENTS.md, Search
				authed.Get("/tree", s.handleRepoTree)
				authed.Get("/blob", s.handleRepoBlob)
				authed.Get("/blame", s.handleRepoBlame)
				authed.Get("/commits", s.handleRepoCommits)
				authed.Get("/branches", s.handleListBranches)
				authed.With(s.requireAuth(true)).Post("/branches", s.handleCreateBranch)
				authed.With(s.requireAuth(true)).Delete("/branches/*", s.handleDeleteBranch)
				authed.Get("/tags", s.handleListTags)
				authed.With(s.requireAuth(true)).Post("/tags", s.handleCreateTag)
				authed.With(s.requireAuth(true)).Delete("/tags/*", s.handleDeleteTag)
				authed.Get("/compare", s.handleCompareRefs)
				authed.With(s.requireAuth(true)).Get("/archive/*", s.handleArchiveRef)
				authed.Get("/codeowners", s.handleCodeOwners)
				authed.Get("/agents-md", s.handleAgentsMD)
				authed.Get("/search", s.handleSearchCode)

				// Repository Memory
				authed.Get("/memory", s.handleListRepoMemory)
				authed.Put("/memory", s.handleUpsertRepoMemory)
				authed.Get("/memory/{key}", s.handleGetRepoMemory)
				authed.Put("/memory/{key}", s.handleUpsertRepoMemory)
				authed.Delete("/memory/{key}", s.handleDeleteRepoMemory)

				// Releases & Immutable Release Assets
				authed.Get("/releases", s.handleListReleases)
				authed.With(s.requireAuth(true)).Post("/releases", s.handleCreateRelease)
				authed.Get("/releases/{release_id}", s.handleGetRelease)
				authed.With(s.requireAuth(true)).Patch("/releases/{release_id}", s.handlePatchRelease)
				authed.With(s.requireAuth(true)).Delete("/releases/{release_id}", s.handleDeleteRelease)
				authed.With(s.requireAuth(true)).Post("/releases/{release_id}/lock", s.handleLockReleaseImmutable)
				authed.With(s.requireAuth(true)).Post("/releases/{release_id}/assets", s.handleUploadReleaseAsset)
				authed.Get("/releases/{release_id}/assets/{asset_id}/download", s.handleDownloadReleaseAsset)
				authed.With(s.requireAuth(true)).Delete("/releases/{release_id}/assets/{asset_id}", s.handleDeleteReleaseAsset)

				// Outbound Webhooks (Human-Only Repo Admin)
				authed.With(s.requireAuth(true)).Get("/webhooks", s.handleListOutboundWebhooks)
				authed.With(s.requireAuth(true)).Post("/webhooks", s.handleCreateOutboundWebhook)
				authed.With(s.requireAuth(true)).Patch("/webhooks/{webhook_id}", s.handlePatchOutboundWebhook)
				authed.With(s.requireAuth(true)).Delete("/webhooks/{webhook_id}", s.handleDeleteOutboundWebhook)
				authed.With(s.requireAuth(true)).Get("/webhooks/{webhook_id}/deliveries", s.handleListWebhookDeliveries)
				authed.With(s.requireAuth(true)).Post("/webhooks/{webhook_id}/deliveries/{delivery_id}/redeliver", s.handleRedeliverWebhook)

				// Audit Log (Human-Only Maintainer/Admin)
				authed.With(s.requireAuth(true)).Get("/audit-events", s.handleListAuditEvents)
			})
		})
	})
}

func (s *Router) recordRepoBlob(repoID, sha256Hex string) {
	if repoID == "" || len(sha256Hex) != 64 {
		return
	}
	s.blobIndexMu.Lock()
	defer s.blobIndexMu.Unlock()
	m := s.repoBlobs[repoID]
	if m == nil {
		m = make(map[string]struct{})
		s.repoBlobs[repoID] = m
	}
	m[sha256Hex] = struct{}{}
}

func (s *Router) hasRecordedRepoBlob(repoID, sha256Hex string) bool {
	s.blobIndexMu.RLock()
	defer s.blobIndexMu.RUnlock()
	m := s.repoBlobs[repoID]
	if m == nil {
		return false
	}
	_, ok := m[sha256Hex]
	return ok
}

func mustMarshalJSONObject(v any) string {
	if v == nil {
		return "{}"
	}
	b, err := json.Marshal(v)
	if err != nil || len(b) == 0 || string(b) == "null" {
		return "{}"
	}
	return string(b)
}

func strPtrIfNonEmpty(s string) *string {
	t := strings.TrimSpace(s)
	if t == "" {
		return nil
	}
	return &t
}
