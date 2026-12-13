package auth

import (
	"context"
	"fmt"

	"github.com/lska367/verset/internal/domain"
)

// Principal represents an authenticated caller (human user and/or scoped token claims)
// evaluated by repository RBAC checks. A nil *Principal (or one with neither User nor Token)
// represents an anonymous unauthenticated caller.
type Principal struct {
	User    *domain.User
	Token   *domain.TokenClaims
	IsAgent bool
}

// PrincipalFromHuman constructs a Principal for an authenticated human user
// (via web session when patClaims is nil, or via vsp_ CLI PAT when patClaims is non-nil).
func PrincipalFromHuman(user *domain.User, patClaims *domain.TokenClaims) *Principal {
	if user == nil && patClaims == nil {
		return nil
	}
	return &Principal{
		User:    user,
		Token:   patClaims,
		IsAgent: false,
	}
}

// PrincipalFromAgent constructs a Principal for an authenticated vsc_ agent capability token.
func PrincipalFromAgent(claims *domain.TokenClaims) *Principal {
	if claims == nil {
		return nil
	}
	return &Principal{
		Token:   claims,
		IsAgent: true,
	}
}

// IsAnonymous reports whether p represents an unauthenticated caller.
func (p *Principal) IsAnonymous() bool {
	return p == nil || (p.User == nil && p.Token == nil)
}

// IsAgentPrincipal reports whether p represents an agent capability token caller.
func (p *Principal) IsAgentPrincipal() bool {
	if p == nil {
		return false
	}
	if p.IsAgent {
		return true
	}
	return p.Token != nil && p.Token.TokenKind == domain.TokenKindAgentCapability
}

// AuthorizeRepoAccess enforces airtight repository RBAC across anonymous callers,
// single-repo agent capability tokens (vsc_), global admins, global read-only viewers,
// repository owners, direct collaborators, nested teams, owning organizations, and visibility.
func AuthorizeRepoAccess(
	ctx context.Context,
	accessStore domain.RepoAccessStore,
	p *Principal,
	repo *domain.Repository,
	required domain.RepoPermission,
) error {
	if repo == nil {
		return fmt.Errorf("%w: repository is required", domain.ErrInvalidInput)
	}
	if !required.Valid() {
		return fmt.Errorf("%w: invalid required repository permission %q", domain.ErrInvalidInput, required)
	}

	// 1. Anonymous caller: ONLY public read is permitted.
	if p.IsAnonymous() {
		if repo.Visibility == domain.VisibilityPublic && required == domain.RepoPermissionRead {
			return nil
		}
		return fmt.Errorf("%w: anonymous caller lacks %s access to %s", domain.ErrForbidden, required, repo.Slug())
	}

	// 2. Agent capability token (vsc_): strict single-repo binding + scope checks.
	// Agents can never perform maintain or admin repository governance operations.
	if p.IsAgentPrincipal() {
		if p.Token == nil || p.Token.TokenKind != domain.TokenKindAgentCapability {
			return fmt.Errorf("%w: invalid agent capability principal", domain.ErrForbidden)
		}
		if p.Token.RepoID == "" || p.Token.RepoID != repo.ID {
			return fmt.Errorf("%w: agent token bound to repo %q cannot access repo %s", domain.ErrForbidden, p.Token.RepoID, repo.ID)
		}
		switch required {
		case domain.RepoPermissionRead:
			if !p.Token.HasScope(domain.ScopeReadRepo) {
				return fmt.Errorf("%w: agent token missing scope %s", domain.ErrForbidden, domain.ScopeReadRepo)
			}
			return nil
		case domain.RepoPermissionTriage, domain.RepoPermissionWrite:
			if !agentTokenHasWriteScope(p.Token) {
				return fmt.Errorf("%w: agent token lacks write scope for %s access on %s", domain.ErrForbidden, required, repo.Slug())
			}
			return nil
		case domain.RepoPermissionMaintain, domain.RepoPermissionAdmin:
			return fmt.Errorf("%w: agent capability tokens cannot hold %s permission on %s", domain.ErrForbidden, required, repo.Slug())
		default:
			return fmt.Errorf("%w: unsupported permission %q", domain.ErrForbidden, required)
		}
	}

	// 3. Human principal (web session or vsp_ CLI PAT).
	if p.User == nil {
		return fmt.Errorf("%w: missing human user in principal", domain.ErrForbidden)
	}
	if !p.User.IsActive {
		return fmt.Errorf("%w: user account %q is inactive", domain.ErrForbidden, p.User.Username)
	}

	// Enforce optional Human CLI PAT repository pin and scopes.
	if p.Token != nil {
		if p.Token.TokenKind != domain.TokenKindHumanCLIPAT {
			return fmt.Errorf("%w: unexpected token kind %q for human principal", domain.ErrForbidden, p.Token.TokenKind)
		}
		if p.Token.RepoID != "" && p.Token.RepoID != repo.ID {
			return fmt.Errorf("%w: PAT scoped to repo %s cannot access repo %s", domain.ErrForbidden, p.Token.RepoID, repo.ID)
		}
		if len(p.Token.Scopes) > 0 {
			if required == domain.RepoPermissionRead && !p.Token.HasScope(domain.ScopeReadRepo) {
				return fmt.Errorf("%w: PAT missing scope %s", domain.ErrForbidden, domain.ScopeReadRepo)
			}
			if required.Rank() > domain.RepoPermissionRead.Rank() && !humanPATHasWriteScope(p.Token) {
				return fmt.Errorf("%w: PAT lacks write scope for %s access", domain.ErrForbidden, required)
			}
		}
	}

	// Global admin has full access across all repositories.
	if p.User.Role == domain.UserRoleAdmin {
		return nil
	}

	// Global viewer role is strictly read-only across all repositories.
	if p.User.Role == domain.UserRoleViewer && required.Rank() > domain.RepoPermissionRead.Rank() {
		return fmt.Errorf("%w: viewer role %q is read-only and cannot perform %s on %s",
			domain.ErrForbidden, p.User.Username, required, repo.Slug())
	}

	// Repository owner holds full RepoPermissionAdmin (for non-viewer active humans).
	if repo.OwnerID == p.User.ID {
		return nil
	}

	effectivePerm := domain.RepoPermissionNone
	if accessStore != nil {
		perm, err := accessStore.GetEffectiveRepoPermission(ctx, repo.ID, p.User.ID)
		if err != nil {
			return err
		}
		effectivePerm = perm
	}

	switch repo.Visibility {
	case domain.VisibilityPrivate:
		// Strictly deny unless explicit collaborator/team/org grant satisfies required.
		// Never apply any implicit read floor on private repositories.
	case domain.VisibilityInternal:
		// Authenticated human users receive at least Read on internal repositories;
		// triage/write/maintain/admin require explicit collaborator/team/org grants.
		effectivePerm = domain.MaxRepoPermission(effectivePerm, domain.RepoPermissionRead)
	case domain.VisibilityPublic:
		// Authenticated human users receive at least Read on public repositories;
		// triage/write/maintain/admin require owner, admin, or explicit grants.
		effectivePerm = domain.MaxRepoPermission(effectivePerm, domain.RepoPermissionRead)
	default:
		// Unknown visibility fails closed.
		effectivePerm = domain.RepoPermissionNone
	}

	if p.User.Role == domain.UserRoleViewer && effectivePerm.Rank() > domain.RepoPermissionRead.Rank() {
		effectivePerm = domain.RepoPermissionRead
	}

	if !effectivePerm.AtLeast(required) {
		return fmt.Errorf("%w: user %q lacks %s permission on %s",
			domain.ErrForbidden, p.User.Username, required, repo.Slug())
	}
	return nil
}

// EffectiveRepoPermission resolves the highest repository permission held by p on repo.
func EffectiveRepoPermission(
	ctx context.Context,
	accessStore domain.RepoAccessStore,
	p *Principal,
	repo *domain.Repository,
) (domain.RepoPermission, error) {
	if repo == nil {
		return domain.RepoPermissionNone, fmt.Errorf("%w: repository is required", domain.ErrInvalidInput)
	}
	if p.IsAnonymous() {
		if repo.Visibility == domain.VisibilityPublic {
			return domain.RepoPermissionRead, nil
		}
		return domain.RepoPermissionNone, nil
	}
	if p.IsAgentPrincipal() {
		if p.Token == nil || p.Token.TokenKind != domain.TokenKindAgentCapability || p.Token.RepoID == "" || p.Token.RepoID != repo.ID {
			return domain.RepoPermissionNone, nil
		}
		if agentTokenHasWriteScope(p.Token) {
			return domain.RepoPermissionWrite, nil
		}
		if p.Token.HasScope(domain.ScopeReadRepo) {
			return domain.RepoPermissionRead, nil
		}
		return domain.RepoPermissionNone, nil
	}
	if p.User == nil || !p.User.IsActive {
		return domain.RepoPermissionNone, nil
	}
	patReadOnly := false
	if p.Token != nil {
		if p.Token.TokenKind != domain.TokenKindHumanCLIPAT {
			return domain.RepoPermissionNone, nil
		}
		if p.Token.RepoID != "" && p.Token.RepoID != repo.ID {
			return domain.RepoPermissionNone, nil
		}
		if len(p.Token.Scopes) > 0 {
			if !p.Token.HasScope(domain.ScopeReadRepo) && !humanPATHasWriteScope(p.Token) {
				return domain.RepoPermissionNone, nil
			}
			if !humanPATHasWriteScope(p.Token) {
				patReadOnly = true
			}
		}
	}

	var perm domain.RepoPermission
	switch {
	case p.User.Role == domain.UserRoleAdmin:
		perm = domain.RepoPermissionAdmin
	case repo.OwnerID == p.User.ID:
		perm = domain.RepoPermissionAdmin
	default:
		if accessStore != nil {
			resolved, err := accessStore.GetEffectiveRepoPermission(ctx, repo.ID, p.User.ID)
			if err != nil {
				return domain.RepoPermissionNone, err
			}
			perm = resolved
		}
		if repo.Visibility == domain.VisibilityPublic || repo.Visibility == domain.VisibilityInternal {
			perm = domain.MaxRepoPermission(perm, domain.RepoPermissionRead)
		} else if repo.Visibility != domain.VisibilityPrivate {
			perm = domain.RepoPermissionNone
		}
	}

	if (p.User.Role == domain.UserRoleViewer || patReadOnly) && perm.Rank() > domain.RepoPermissionRead.Rank() {
		perm = domain.RepoPermissionRead
	}
	if p.Token != nil && len(p.Token.Scopes) > 0 && !p.Token.HasScope(domain.ScopeReadRepo) && perm == domain.RepoPermissionRead {
		perm = domain.RepoPermissionNone
	}
	return perm, nil
}

// CanAdministerRepo reports whether p has administrative privileges (RepoPermissionAdmin) on repo.
func CanAdministerRepo(
	ctx context.Context,
	accessStore domain.RepoAccessStore,
	p *Principal,
	repo *domain.Repository,
) bool {
	return AuthorizeRepoAccess(ctx, accessStore, p, repo, domain.RepoPermissionAdmin) == nil
}

func agentTokenHasWriteScope(claims *domain.TokenClaims) bool {
	if claims == nil {
		return false
	}
	return claims.HasScope(domain.ScopeWriteChanges) ||
		claims.HasScope(domain.ScopeWriteIntentPlan) ||
		claims.HasScope(domain.ScopeExecVerify) ||
		claims.HasScope(domain.ScopeWriteTelemetry) ||
		claims.HasScope(domain.ScopeWriteReviewFeedback)
}

func humanPATHasWriteScope(claims *domain.TokenClaims) bool {
	if claims == nil {
		return false
	}
	return claims.HasScope(domain.ScopeWriteChanges) ||
		claims.HasScope(domain.ScopeWriteIntentPlan) ||
		claims.HasScope(domain.ScopeWriteReviewFeedback) ||
		claims.HasScope(domain.ScopeExecVerify) ||
		claims.HasScope(domain.ScopeWriteTelemetry)
}
