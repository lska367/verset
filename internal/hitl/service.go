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

	"github.com/verset-dev/verset/internal/auth"
	"github.com/verset-dev/verset/internal/domain"
	"github.com/verset-dev/verset/internal/vcs/jjengine"
)

// ActorMeta carries optional HTTP/MCP transport provenance for audit logging.
type ActorMeta struct {
	ClientIP  string `json:"client_ip,omitempty"`
	RequestID string `json:"request_id,omitempty"`
}

// Dependencies configures a hitl.Service instance.
type Dependencies struct {
	Store  domain.Store
	Auth   *auth.TokenService
	Engine jjengine.Engine
	Clock  func() time.Time
}

// Service coordinates HITL-1 plan approval, code review gating, anchored
// comments, and human-only stack merging.
type Service struct {
	store  domain.Store
	auth   *auth.TokenService
	engine jjengine.Engine
	clock  func() time.Time
}

// NewService constructs a HITL Service. Store is required; Auth defaults to a
// TokenService wrapping Store if omitted; Engine is required for MergeStack.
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
	return &Service{
		store:  deps.Store,
		auth:   tokSvc,
		engine: deps.Engine,
		clock:  clk,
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
