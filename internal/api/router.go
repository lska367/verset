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
	"github.com/verset-dev/verset/internal/auth"
	"github.com/verset-dev/verset/internal/config"
	"github.com/verset-dev/verset/internal/domain"
	"github.com/verset-dev/verset/internal/hitl"
	"github.com/verset-dev/verset/internal/vcs/jjengine"
	"github.com/verset-dev/verset/internal/vcs/mirror"
	"github.com/verset-dev/verset/internal/verify"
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
}

// Router implements Verset's REST API v1, OTLP HTTP/JSON collector bridge, and upstream webhooks.
type Router struct {
	cfg         *config.Config
	store       domain.Store
	blobs       domain.BlobStore
	engine      jjengine.Engine
	tokens      *auth.TokenService
	hitl        *hitl.Service
	verify      *verify.Orchestrator
	mirror      *mirror.Syncer
	sessions    auth.HumanSessionAuthenticator
	webhook     WebhookConfig
	nowFn       func() time.Time
	idempotency *IdempotencyStore
	handler     http.Handler

	// repoBlobs records recent (repoID, sha256) associations for trajectory blobs uploaded
	// prior to or without a linked change_id so GET .../blobs/{sha256} remains strictly repo-scoped.
	blobIndexMu sync.RWMutex
	repoBlobs   map[string]map[string]struct{}
}

// NewRouter constructs a configured API Router with all /api/v1 routes mounted.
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
			Clock:         nowFn,
		})
	}
	hitlSvc := deps.HITL
	if hitlSvc == nil {
		var err error
		hitlSvc, err = hitl.NewService(hitl.Dependencies{
			Store:  deps.Store,
			Auth:   tokens,
			Engine: deps.Engine,
			Clock:  nowFn,
		})
		if err != nil {
			return nil, err
		}
	}
	blobs := deps.Blobs
	verifyOrch := deps.Verify
	if verifyOrch == nil && blobs != nil {
		verifyOrch = verify.NewOrchestrator(
			deps.Config,
			deps.Store,
			blobs,
			deps.Engine,
			nil,
			verify.WithTokenService(tokens),
			verify.WithClock(nowFn),
		)
	}
	mirrorSyncer := deps.Mirror
	if mirrorSyncer == nil && deps.Config != nil {
		mirrorSyncer = mirror.NewSyncer(deps.Config, deps.Store, deps.Engine)
	}
	if deps.Webhook.GetenvFunc == nil {
		deps.Webhook.GetenvFunc = os.Getenv
	}

	rt := &Router{
		cfg:         deps.Config,
		store:       deps.Store,
		blobs:       blobs,
		engine:      deps.Engine,
		tokens:      tokens,
		hitl:        hitlSvc,
		verify:      verifyOrch,
		mirror:      mirrorSyncer,
		sessions:    deps.Sessions,
		webhook:     deps.Webhook,
		nowFn:       nowFn,
		idempotency: NewIdempotencyStore(defaultIdempotencyMaxKeys, defaultIdempotencyTTL, nowFn),
		repoBlobs:   make(map[string]map[string]struct{}),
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

// Mount attaches the full /api/v1 route tree onto an existing chi.Router.
func (s *Router) Mount(r chi.Router) {
	r.Route("/api/v1", func(apiR chi.Router) {
		apiR.Use(requestIDMiddleware)

		// Unauthenticated endpoints
		apiR.Get("/healthz", s.handleHealthz)
		apiR.Post("/webhooks/upstream/{provider}", s.handleUpstreamWebhook)

		// OTLP/HTTP JSON Collector Bridge (Bearer vsc_ or vsp_)
		apiR.With(s.requireAuth(false), s.idempotencyMiddleware).Post("/otel/v1/traces", s.handleOTLPTraces)

		// Alias route matching internal/verify/webhook.go callback_url format
		apiR.With(s.idempotencyMiddleware).Post("/verification-bundles/{bundle_id}/ingest", s.handleIngestVerificationBundleByID)

		// Top-level Agents & Repositories
		apiR.With(s.requireAuth(true), s.idempotencyMiddleware).Post("/agents", s.handleCreateAgent)
		apiR.With(s.requireAuth(false)).Get("/agents", s.handleListAgents)

		apiR.With(s.requireAuth(true), s.idempotencyMiddleware).Post("/repositories", s.handleCreateRepository)
		apiR.With(s.requireAuth(false)).Get("/repositories", s.handleListRepositories)

		// Repository-scoped endpoints (single-repo vsc_ enforcement + idempotency on POST)
		apiR.Route("/repositories/{owner}/{repo}", func(repoR chi.Router) {
			// External callback or bearer auth for CI verification ingestion must peek repo cleanly first
			repoR.With(s.idempotencyMiddleware).Post("/verifications/bundles", s.handleIngestVerificationBundle)

			repoR.Group(func(authed chi.Router) {
				authed.Use(s.resolveRepoAndAuth(false))
				authed.Use(s.idempotencyMiddleware)

				authed.Get("/", s.handleGetRepository)
				authed.With(s.requireAuth(true)).Patch("/", s.handlePatchRepository)
				authed.With(s.requireAuth(true)).Put("/mirror", s.handleUpdateMirror)
				authed.With(s.requireAuth(true)).Post("/mirror/sync", s.handleSyncMirror)

				// Capability Tokens (Human-Only)
				authed.With(s.requireAuth(true)).Post("/tokens", s.handleMintToken)
				authed.With(s.requireAuth(true)).Get("/tokens", s.handleListTokens)
				authed.With(s.requireAuth(true)).Delete("/tokens/{token_id}", s.handleRevokeToken)
				authed.With(s.requireAuth(true)).Post("/tokens/{token_id}/untaint", s.handleUntaintToken)

				// Intents & HITL-1 Plan Gate
				authed.Post("/intents", s.handleCreateIntent)
				authed.Get("/intents", s.handleListIntents)
				authed.Get("/intents/{intent_id}", s.handleGetIntent)
				authed.Post("/intents/{intent_id}/plan", s.handleProposePlan)
				authed.With(s.requireAuth(true)).Post("/intents/{intent_id}/plan/decision", s.handlePlanDecision)

				// ChangeStacks, Changes, Diffs, Comments, Reviews, Merge
				authed.Get("/stacks", s.handleListStacks)
				authed.Get("/stacks/{stack_id}", s.handleGetStack)
				authed.With(s.requireAuth(true)).Post("/stacks/{stack_id}/merge", s.handleMergeStack)

				authed.Get("/changes/{jj_change_id}/diff", s.handleGetChangeDiff)
				authed.Get("/changes/{jj_change_id}/comments", s.handleListComments)
				authed.Post("/changes/{jj_change_id}/comments", s.handleCreateComment)
				authed.With(s.requireAuth(true)).Post("/changes/{jj_change_id}/comments/{comment_id}/resolve", s.handleResolveComment)
				authed.Get("/changes/{jj_change_id}/reviews", s.handleListReviews)
				authed.Post("/changes/{jj_change_id}/reviews", s.handleSubmitReview)

				// AgentRuns, Verifications, Blobs
				authed.Post("/agent-runs", s.handleCreateAgentRun)
				authed.Get("/changes/{jj_change_id}/agent-runs", s.handleListChangeAgentRuns)

				authed.Post("/verifications/trigger", s.handleTriggerVerification)
				authed.Get("/verifications", s.handleListVerifications)
				authed.Get("/verifications/{bundle_id}", s.handleGetVerificationBundle)

				authed.Get("/blobs/{sha256}", s.handleGetBlob)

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
