// Package hitl implements Human-in-the-Loop (HITL) control gates:
// HITL-1 Plan Gate lifecycle, Author/Approver anti-self-approval review
// decision tree with anchored review comments, and human-only safe merge
// orchestration over jjengine.
package hitl

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/lska367/verset/internal/auth"
	"github.com/lska367/verset/internal/domain"
	"github.com/lska367/verset/internal/events"
	"github.com/lska367/verset/internal/vcs/jjengine"
)

// EventEmitter publishes real-time SSE events, user notifications, and outbound webhooks.
// Satisfied directly by *events.Service.
type EventEmitter interface {
	Emit(ctx context.Context, ev events.Event, notifyUserIDs []string, title, body, targetType, targetID string) error
}

// RebasedChangeResult captures the post-rebase VCS state of a single Change in a stack.
type RebasedChangeResult struct {
	JJChangeID    string   `json:"jj_change_id"`
	NewCommitSHA  string   `json:"new_commit_sha"`
	NewTreeSHA    string   `json:"new_tree_sha"`
	ParentSHAs    []string `json:"parent_commit_shas,omitempty"`
	HasConflicts  bool     `json:"has_conflicts"`
	ConflictFiles []string `json:"conflict_files,omitempty"`
	ChangedFiles  []string `json:"changed_files,omitempty"`
}

// StackRebaseOutcome aggregates the VCS rebase results returned by StackRebaser.
type StackRebaseOutcome struct {
	NewBaseCommitSHA string                `json:"new_base_commit_sha,omitempty"`
	JJOpID           string                `json:"jj_op_id,omitempty"`
	Changes          []RebasedChangeResult `json:"changes"`
}

// StackRebaser rebases an ordered sequence of Jujutsu changes onto a repository's trunk branch.
type StackRebaser interface {
	RebaseStackOntoTrunk(ctx context.Context, repoPath, trunkBranch string, orderedChangeIDs []string) (*StackRebaseOutcome, error)
}

// PatchApplier applies a controlled unified diff or file_ops mutation onto a Change.
// Satisfied directly by jjengine.Engine / *jjengine.Service.
type PatchApplier interface {
	ApplyPatch(ctx context.Context, req jjengine.ApplyPatchRequest) (*jjengine.ApplyPatchResult, error)
}

// AttestationVerifier verifies cryptographic in-toto DSSE attestation envelopes.
type AttestationVerifier interface {
	VerifyDSSE(envelope []byte) error
}

// AttestationVerifierFunc adapts a plain function to AttestationVerifier.
type AttestationVerifierFunc func(envelope []byte) error

// VerifyDSSE invokes f(envelope).
func (f AttestationVerifierFunc) VerifyDSSE(envelope []byte) error {
	return f(envelope)
}

// CodeOwnersMatcher resolves required CODEOWNERS entries for a list of repository file paths.
type CodeOwnersMatcher interface {
	MatchOwnersForPaths(ctx context.Context, repoPath, ref string, paths []string) ([]string, error)
}

// CodeOwnersMatcherFunc adapts a plain function to CodeOwnersMatcher.
type CodeOwnersMatcherFunc func(ctx context.Context, repoPath, ref string, paths []string) ([]string, error)

// MatchOwnersForPaths invokes f.
func (f CodeOwnersMatcherFunc) MatchOwnersForPaths(ctx context.Context, repoPath, ref string, paths []string) ([]string, error) {
	return f(ctx, repoPath, ref, paths)
}

// ActorMeta carries optional HTTP/MCP transport provenance for audit logging.
type ActorMeta struct {
	ClientIP  string `json:"client_ip,omitempty"`
	RequestID string `json:"request_id,omitempty"`
}

// Dependencies configures a hitl.Service instance.
// All Phase 2/3 ports (Blobs, Events, StackRebaser, PatchApplier, AttestationVerifier,
// CodeOwners, RepoPathResolver) are optional so existing constructors remain 100% compatible.
type Dependencies struct {
	Store               domain.Store
	Auth                *auth.TokenService
	Engine              jjengine.Engine
	Clock               func() time.Time
	Blobs               domain.BlobStore
	Events              EventEmitter
	StackRebaser        StackRebaser
	PatchApplier        PatchApplier
	AttestationVerifier AttestationVerifier
	CodeOwners          CodeOwnersMatcher
	RepoPathResolver    func(repo *domain.Repository) string
}

// Service coordinates HITL-1 plan approval, code review gating, anchored
// comments, stack lifecycle operations, and human-only stack merging.
type Service struct {
	store               domain.Store
	auth                *auth.TokenService
	engine              jjengine.Engine
	clock               func() time.Time
	blobs               domain.BlobStore
	events              EventEmitter
	stackRebaser        StackRebaser
	patchApplier        PatchApplier
	attestationVerifier AttestationVerifier
	codeOwners          CodeOwnersMatcher
	repoPathResolver    func(repo *domain.Repository) string
}

// NewService constructs a HITL Service. Store is required; Auth defaults to a
// TokenService wrapping Store if omitted; Engine is required for MergeStack;
// PatchApplier defaults to Engine when omitted.
func NewService(deps Dependencies) (*Service, error) {
	if deps.Store == nil {
		return nil, errors.New("hitl: store dependency is required")
	}
	tokSvc := deps.Auth
	if tokSvc == nil {
		tokSvc = auth.NewTokenServiceFromStore(deps.Store)
	}
	clk := deps.Clock
	if clk == nil {
		clk = func() time.Time { return time.Now().UTC() }
	}
	patchApplier := deps.PatchApplier
	if patchApplier == nil && deps.Engine != nil {
		patchApplier = deps.Engine
	}
	return &Service{
		store:               deps.Store,
		auth:                tokSvc,
		engine:              deps.Engine,
		clock:               clk,
		blobs:               deps.Blobs,
		events:              deps.Events,
		stackRebaser:        deps.StackRebaser,
		patchApplier:        patchApplier,
		attestationVerifier: deps.AttestationVerifier,
		codeOwners:          deps.CodeOwners,
		repoPathResolver:    deps.RepoPathResolver,
	}, nil
}

// NewServiceFromStore constructs a HITL Service using default auth and clock wiring.
func NewServiceFromStore(store domain.Store, engine jjengine.Engine) (*Service, error) {
	return NewService(Dependencies{
		Store:  store,
		Engine: engine,
	})
}

func (s *Service) nowUTC() string {
	return domain.FormatUTC(s.clock())
}

// resolveHumanActor ensures the caller is a real active human user and NOT an
// agent capability token (vsc_*). Human CLI PATs (vsp_*) are permitted when
// bound to the matching active operator.
func (s *Service) resolveHumanActor(
	ctx context.Context,
	userID string,
	claims *domain.TokenClaims,
	eventType string,
	resourceType string,
	resourceID *string,
	repoID *string,
	meta ActorMeta,
) (*domain.User, error) {
	if claims != nil && claims.TokenKind == domain.TokenKindAgentCapability {
		var agentID, tokenID *string
		if claims.AgentIdentityID != "" {
			aid := claims.AgentIdentityID
			agentID = &aid
		}
		if claims.TokenID != "" {
			tid := claims.TokenID
			tokenID = &tid
		}
		var actorUID *string
		if claims.OperatorID != "" {
			uid := claims.OperatorID
			actorUID = &uid
		}
		s.appendAudit(ctx, s.store, domain.AuditEvent{
			RepoID:            repoID,
			ActorUserID:       actorUID,
			ActorAgentID:      agentID,
			CapabilityTokenID: tokenID,
			EventType:         eventType,
			Severity:          domain.AuditSeveritySecurityBlock,
			ResourceType:      resourceType,
			ResourceID:        resourceID,
			Outcome:           domain.AuditOutcomeDenied,
			ClientIP:          ptrIfNonEmpty(meta.ClientIP),
			RequestID:         ptrIfNonEmpty(meta.RequestID),
			MetadataJSON: marshalMetadata(map[string]any{
				"reason": "agent capability token cannot execute human-only gate",
			}),
		})
		return nil, fmt.Errorf("%w: agent capability tokens cannot execute human-only %s", domain.ErrForbidden, resourceType)
	}

	resolvedID := strings.TrimSpace(userID)
	if claims != nil && claims.TokenKind == domain.TokenKindHumanCLIPAT {
		if resolvedID == "" {
			resolvedID = strings.TrimSpace(claims.OperatorID)
		} else if resolvedID != strings.TrimSpace(claims.OperatorID) {
			return nil, fmt.Errorf("%w: actor user_id does not match authenticated human PAT", domain.ErrForbidden)
		}
	}
	if resolvedID == "" {
		return nil, fmt.Errorf("%w: human actor user_id is required", domain.ErrInvalidInput)
	}

	user, err := s.store.GetUserByID(ctx, resolvedID)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return nil, fmt.Errorf("%w: user %s", domain.ErrNotFound, resolvedID)
		}
		return nil, err
	}
	if !user.IsActive {
		return nil, fmt.Errorf("%w: user %s is inactive", domain.ErrForbidden, resolvedID)
	}
	return user, nil
}

// resolveRepoAndPolicy verifies repository existence and parses its typed RepoPolicy.
func (s *Service) resolveRepoAndPolicy(ctx context.Context, repoID string) (*domain.Repository, domain.RepoPolicy, error) {
	if strings.TrimSpace(repoID) == "" {
		return nil, domain.RepoPolicy{}, fmt.Errorf("%w: repo_id is required", domain.ErrInvalidInput)
	}
	repo, err := s.store.GetRepositoryByID(ctx, repoID)
	if err != nil {
		return nil, domain.RepoPolicy{}, err
	}
	policy, err := domain.ParseRepoPolicy(repo.PolicyJSON)
	if err != nil {
		return nil, domain.RepoPolicy{}, fmt.Errorf("%w: parse repo policy: %v", domain.ErrInvalidInput, err)
	}
	return repo, policy, nil
}

// resolveChange looks up a Change by internal UUIDv7 (ChangeID) or (RepoID, JJChangeID).
func (s *Service) resolveChange(ctx context.Context, repoID, changeID, jjChangeID string) (*domain.Change, error) {
	repoID = strings.TrimSpace(repoID)
	changeID = strings.TrimSpace(changeID)
	jjChangeID = strings.TrimSpace(jjChangeID)

	if changeID != "" {
		ch, err := s.store.GetChangeByID(ctx, changeID)
		if err != nil {
			return nil, err
		}
		if repoID != "" && ch.RepoID != repoID {
			return nil, fmt.Errorf("%w: change %s not in repository %s", domain.ErrNotFound, changeID, repoID)
		}
		if jjChangeID != "" && ch.JJChangeID != jjChangeID {
			return nil, fmt.Errorf("%w: change_id %s does not match jj_change_id %s", domain.ErrInvalidInput, changeID, jjChangeID)
		}
		return ch, nil
	}

	if jjChangeID != "" {
		if repoID == "" {
			return nil, fmt.Errorf("%w: repo_id is required when resolving by jj_change_id", domain.ErrInvalidInput)
		}
		return s.store.GetChangeByJJID(ctx, repoID, jjChangeID)
	}

	return nil, fmt.Errorf("%w: change_id or jj_change_id is required", domain.ErrInvalidInput)
}

func (s *Service) appendAudit(ctx context.Context, st domain.Store, evt domain.AuditEvent) {
	if st == nil {
		return
	}
	if evt.ID == "" {
		evt.ID = domain.MustNewID()
	}
	if evt.CreatedAt == "" {
		evt.CreatedAt = s.nowUTC()
	}
	if strings.TrimSpace(evt.MetadataJSON) == "" {
		evt.MetadataJSON = "{}"
	}
	_ = st.AppendAuditEvent(ctx, &evt)
}

func marshalMetadata(v any) string {
	if v == nil {
		return "{}"
	}
	b, err := json.Marshal(v)
	if err != nil {
		return "{}"
	}
	return string(b)
}

func ptrIfNonEmpty(s string) *string {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	return &s
}

func normalizeJSONObject(raw, fieldName string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "{}", nil
	}
	if !json.Valid([]byte(trimmed)) {
		return "", fmt.Errorf("%w: %s must be valid JSON", domain.ErrInvalidInput, fieldName)
	}
	var compact strings.Builder
	var anyVal any
	if err := json.Unmarshal([]byte(trimmed), &anyVal); err != nil {
		return "", fmt.Errorf("%w: %s invalid JSON: %v", domain.ErrInvalidInput, fieldName, err)
	}
	b, err := json.Marshal(anyVal)
	if err != nil {
		return "", fmt.Errorf("%w: %s marshal JSON: %v", domain.ErrInvalidInput, fieldName, err)
	}
	compact.Write(b)
	return compact.String(), nil
}

func (s *Service) emitEvent(
	ctx context.Context,
	ev events.Event,
	notifyUserIDs []string,
	title, body, targetType, targetID string,
) {
	if s == nil || s.events == nil {
		return
	}
	if strings.TrimSpace(ev.Timestamp) == "" {
		ev.Timestamp = s.nowUTC()
	}
	_ = s.events.Emit(ctx, ev, notifyUserIDs, title, body, targetType, targetID)
}

func (s *Service) resolveRepoPath(repo *domain.Repository) string {
	if repo == nil {
		return ""
	}
	if s.repoPathResolver != nil {
		if p := strings.TrimSpace(s.repoPathResolver(repo)); p != "" {
			return p
		}
	}
	if p := strings.TrimSpace(repo.StorageRelPath); p != "" {
		return p
	}
	return repo.ID
}

func notifyIfDifferent(recipientUserID, actorUserID string) []string {
	recipient := strings.TrimSpace(recipientUserID)
	actor := strings.TrimSpace(actorUserID)
	if recipient == "" || recipient == actor {
		return nil
	}
	return []string{recipient}
}
