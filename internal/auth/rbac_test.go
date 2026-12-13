package auth_test

import (
	"context"
	"errors"
	"testing"

	"github.com/lska367/verset/internal/auth"
	"github.com/lska367/verset/internal/domain"
)

type stubRepoAccessStore struct {
	perms map[string]domain.RepoPermission // key: repoID + ":" + userID
	err   error
}

func (s *stubRepoAccessStore) UpsertRepoCollaborator(context.Context, *domain.RepoCollaborator) error {
	return nil
}
func (s *stubRepoAccessStore) GetRepoCollaborator(context.Context, string, string) (*domain.RepoCollaborator, error) {
	return nil, domain.ErrNotFound
}
func (s *stubRepoAccessStore) ListRepoCollaborators(context.Context, string) ([]domain.RepoCollaborator, error) {
	return nil, nil
}
func (s *stubRepoAccessStore) RemoveRepoCollaborator(context.Context, string, string) error {
	return nil
}
func (s *stubRepoAccessStore) UpsertRepoTeamAccess(context.Context, *domain.RepoTeamAccess) error {
	return nil
}
func (s *stubRepoAccessStore) ListRepoTeams(context.Context, string) ([]domain.RepoTeamAccess, error) {
	return nil, nil
}
func (s *stubRepoAccessStore) RemoveRepoTeamAccess(context.Context, string, string) error {
	return nil
}
func (s *stubRepoAccessStore) GetEffectiveRepoPermission(_ context.Context, repoID, userID string) (domain.RepoPermission, error) {
	if s.err != nil {
		return domain.RepoPermissionNone, s.err
	}
	return s.perms[repoID+":"+userID], nil
}

func TestAuthorizeRepoAccessMatrix(t *testing.T) {
	ctx := context.Background()

	owner := &domain.User{ID: domain.MustNewID(), Username: "alice", Role: domain.UserRoleMember, IsActive: true}
	member := &domain.User{ID: domain.MustNewID(), Username: "bob", Role: domain.UserRoleMember, IsActive: true}
	collabWrite := &domain.User{ID: domain.MustNewID(), Username: "carol", Role: domain.UserRoleMember, IsActive: true}
	collabAdmin := &domain.User{ID: domain.MustNewID(), Username: "dave", Role: domain.UserRoleMember, IsActive: true}
	admin := &domain.User{ID: domain.MustNewID(), Username: "root", Role: domain.UserRoleAdmin, IsActive: true}
	viewer := &domain.User{ID: domain.MustNewID(), Username: "viewer", Role: domain.UserRoleViewer, IsActive: true}
	inactiveOwner := &domain.User{ID: owner.ID, Username: "alice", Role: domain.UserRoleMember, IsActive: false}

	privRepo := &domain.Repository{ID: domain.MustNewID(), OwnerID: owner.ID, OwnerSlug: "alice", Name: "secret", Visibility: domain.VisibilityPrivate}
	intRepo := &domain.Repository{ID: domain.MustNewID(), OwnerID: owner.ID, OwnerSlug: "alice", Name: "internal", Visibility: domain.VisibilityInternal}
	pubRepo := &domain.Repository{ID: domain.MustNewID(), OwnerID: owner.ID, OwnerSlug: "alice", Name: "public", Visibility: domain.VisibilityPublic}
	viewerOwnedRepo := &domain.Repository{ID: domain.MustNewID(), OwnerID: viewer.ID, OwnerSlug: "viewer", Name: "v-priv", Visibility: domain.VisibilityPrivate}

	store := &stubRepoAccessStore{
		perms: map[string]domain.RepoPermission{
			privRepo.ID + ":" + collabWrite.ID: domain.RepoPermissionWrite,
			privRepo.ID + ":" + collabAdmin.ID: domain.RepoPermissionAdmin,
			intRepo.ID + ":" + collabWrite.ID:  domain.RepoPermissionWrite,
			pubRepo.ID + ":" + collabWrite.ID:  domain.RepoPermissionWrite,
			privRepo.ID + ":" + viewer.ID:      domain.RepoPermissionNone, // unrelated viewer on private
		},
	}

	// Input validation
	if err := auth.AuthorizeRepoAccess(ctx, store, nil, nil, domain.RepoPermissionRead); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("nil repo err = %v, want ErrInvalidInput", err)
	}
	if err := auth.AuthorizeRepoAccess(ctx, store, nil, pubRepo, domain.RepoPermissionNone); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("invalid required perm err = %v, want ErrInvalidInput", err)
	}

	// 1. Anonymous callers (both nil and empty Principal)
	for _, anon := range []*auth.Principal{nil, {}} {
		if err := auth.AuthorizeRepoAccess(ctx, store, anon, pubRepo, domain.RepoPermissionRead); err != nil {
			t.Fatalf("anonymous read on public repo should succeed: %v", err)
		}
		for _, perm := range []domain.RepoPermission{domain.RepoPermissionTriage, domain.RepoPermissionWrite, domain.RepoPermissionMaintain, domain.RepoPermissionAdmin} {
			if err := auth.AuthorizeRepoAccess(ctx, store, anon, pubRepo, perm); !errors.Is(err, domain.ErrForbidden) {
				t.Fatalf("anonymous %s on public repo err = %v, want ErrForbidden", perm, err)
			}
		}
		if err := auth.AuthorizeRepoAccess(ctx, store, anon, intRepo, domain.RepoPermissionRead); !errors.Is(err, domain.ErrForbidden) {
			t.Fatalf("anonymous read on internal repo err = %v, want ErrForbidden", err)
		}
		if err := auth.AuthorizeRepoAccess(ctx, store, anon, privRepo, domain.RepoPermissionRead); !errors.Is(err, domain.ErrForbidden) {
			t.Fatalf("anonymous read on private repo err = %v, want ErrForbidden", err)
		}
		if auth.CanAdministerRepo(ctx, store, anon, pubRepo) {
			t.Fatal("anonymous must never administer repo")
		}
	}

	// 2. Global admin
	adminP := auth.PrincipalFromHuman(admin, nil)
	for _, repo := range []*domain.Repository{privRepo, intRepo, pubRepo} {
		for _, perm := range []domain.RepoPermission{domain.RepoPermissionRead, domain.RepoPermissionTriage, domain.RepoPermissionWrite, domain.RepoPermissionMaintain, domain.RepoPermissionAdmin} {
			if err := auth.AuthorizeRepoAccess(ctx, store, adminP, repo, perm); err != nil {
				t.Fatalf("global admin %s on %s failed: %v", perm, repo.Name, err)
			}
		}
		if !auth.CanAdministerRepo(ctx, store, adminP, repo) {
			t.Fatalf("global admin CanAdministerRepo(%s) = false, want true", repo.Name)
		}
	}

	// Repo-pinned PAT and read-only PAT restrict even global admins.
	pinnedPAT := auth.PrincipalFromHuman(admin, &domain.TokenClaims{
		TokenKind: domain.TokenKindHumanCLIPAT,
		RepoID:    privRepo.ID,
		Scopes:    []string{string(domain.ScopeReadRepo), string(domain.ScopeWriteChanges)},
	})
	if err := auth.AuthorizeRepoAccess(ctx, store, pinnedPAT, pubRepo, domain.RepoPermissionRead); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("cross-repo PAT err = %v, want ErrForbidden", err)
	}
	readOnlyPAT := auth.PrincipalFromHuman(owner, &domain.TokenClaims{
		TokenKind: domain.TokenKindHumanCLIPAT,
		Scopes:    []string{string(domain.ScopeReadRepo)},
	})
	if err := auth.AuthorizeRepoAccess(ctx, store, readOnlyPAT, privRepo, domain.RepoPermissionRead); err != nil {
		t.Fatalf("read-only PAT read should pass: %v", err)
	}
	if err := auth.AuthorizeRepoAccess(ctx, store, readOnlyPAT, privRepo, domain.RepoPermissionWrite); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("read-only PAT write err = %v, want ErrForbidden", err)
	}

	// 3. Repository owner (active vs inactive)
	ownerP := auth.PrincipalFromHuman(owner, nil)
	for _, perm := range []domain.RepoPermission{domain.RepoPermissionRead, domain.RepoPermissionWrite, domain.RepoPermissionMaintain, domain.RepoPermissionAdmin} {
		if err := auth.AuthorizeRepoAccess(ctx, store, ownerP, privRepo, perm); err != nil {
			t.Fatalf("owner %s on private repo failed: %v", perm, err)
		}
	}
	if !auth.CanAdministerRepo(ctx, store, ownerP, privRepo) {
		t.Fatal("owner CanAdministerRepo = false, want true")
	}
	if err := auth.AuthorizeRepoAccess(ctx, store, auth.PrincipalFromHuman(inactiveOwner, nil), privRepo, domain.RepoPermissionRead); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("inactive owner err = %v, want ErrForbidden", err)
	}

	// 4. Unrelated member across Private, Internal, Public
	memberP := auth.PrincipalFromHuman(member, nil)
	if err := auth.AuthorizeRepoAccess(ctx, store, memberP, privRepo, domain.RepoPermissionRead); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("unrelated member read on private repo err = %v, want ErrForbidden", err)
	}
	if err := auth.AuthorizeRepoAccess(ctx, store, memberP, privRepo, domain.RepoPermissionWrite); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("unrelated member write on private repo err = %v, want ErrForbidden", err)
	}
	if err := auth.AuthorizeRepoAccess(ctx, store, memberP, intRepo, domain.RepoPermissionRead); err != nil {
		t.Fatalf("authenticated member read on internal repo failed: %v", err)
	}
	if err := auth.AuthorizeRepoAccess(ctx, store, memberP, intRepo, domain.RepoPermissionWrite); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("unrelated member write on internal repo err = %v, want ErrForbidden", err)
	}
	if err := auth.AuthorizeRepoAccess(ctx, store, memberP, pubRepo, domain.RepoPermissionRead); err != nil {
		t.Fatalf("authenticated member read on public repo failed: %v", err)
	}
	if err := auth.AuthorizeRepoAccess(ctx, store, memberP, pubRepo, domain.RepoPermissionWrite); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("unrelated member write on public repo err = %v, want ErrForbidden", err)
	}

	// 5. Explicit collaborator grants on private repo
	collabWriteP := auth.PrincipalFromHuman(collabWrite, nil)
	if err := auth.AuthorizeRepoAccess(ctx, store, collabWriteP, privRepo, domain.RepoPermissionRead); err != nil {
		t.Fatalf("write collaborator read failed: %v", err)
	}
	if err := auth.AuthorizeRepoAccess(ctx, store, collabWriteP, privRepo, domain.RepoPermissionWrite); err != nil {
		t.Fatalf("write collaborator write failed: %v", err)
	}
	if err := auth.AuthorizeRepoAccess(ctx, store, collabWriteP, privRepo, domain.RepoPermissionMaintain); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("write collaborator maintain err = %v, want ErrForbidden", err)
	}
	if auth.CanAdministerRepo(ctx, store, collabWriteP, privRepo) {
		t.Fatal("write collaborator must not administer repo")
	}

	collabAdminP := auth.PrincipalFromHuman(collabAdmin, nil)
	if !auth.CanAdministerRepo(ctx, store, collabAdminP, privRepo) {
		t.Fatal("admin collaborator should satisfy CanAdministerRepo")
	}

	// 6. Global RoleViewer: read-only everywhere, strictly denied on private unless explicitly granted.
	viewerP := auth.PrincipalFromHuman(viewer, nil)
	if err := auth.AuthorizeRepoAccess(ctx, store, viewerP, privRepo, domain.RepoPermissionRead); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("unrelated viewer read on private repo err = %v, want ErrForbidden", err)
	}
	if err := auth.AuthorizeRepoAccess(ctx, store, viewerP, intRepo, domain.RepoPermissionRead); err != nil {
		t.Fatalf("viewer read on internal repo failed: %v", err)
	}
	if err := auth.AuthorizeRepoAccess(ctx, store, viewerP, intRepo, domain.RepoPermissionWrite); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("viewer write on internal repo err = %v, want ErrForbidden", err)
	}
	if err := auth.AuthorizeRepoAccess(ctx, store, viewerP, pubRepo, domain.RepoPermissionRead); err != nil {
		t.Fatalf("viewer read on public repo failed: %v", err)
	}
	if err := auth.AuthorizeRepoAccess(ctx, store, viewerP, pubRepo, domain.RepoPermissionWrite); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("viewer write on public repo err = %v, want ErrForbidden", err)
	}
	// Even if a viewer is explicitly granted write on private repo, viewer remains strictly read-only.
	store.perms[privRepo.ID+":"+viewer.ID] = domain.RepoPermissionWrite
	if err := auth.AuthorizeRepoAccess(ctx, store, viewerP, privRepo, domain.RepoPermissionRead); err != nil {
		t.Fatalf("collaborator viewer read on private repo failed: %v", err)
	}
	if err := auth.AuthorizeRepoAccess(ctx, store, viewerP, privRepo, domain.RepoPermissionWrite); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("collaborator viewer write err = %v, want ErrForbidden", err)
	}
	// Viewer owning a private repo can read it, but still cannot write/administer.
	if err := auth.AuthorizeRepoAccess(ctx, store, viewerP, viewerOwnedRepo, domain.RepoPermissionRead); err != nil {
		t.Fatalf("viewer read on own repo failed: %v", err)
	}
	if auth.CanAdministerRepo(ctx, store, viewerP, viewerOwnedRepo) {
		t.Fatal("viewer must never administer repo")
	}

	// 7. Agent capability tokens (vsc_): single-repo bound + scope checked, never maintain/admin.
	agentRW := auth.PrincipalFromAgent(&domain.TokenClaims{
		TokenKind: domain.TokenKindAgentCapability,
		RepoID:    privRepo.ID,
		Scopes:    []string{string(domain.ScopeReadRepo), string(domain.ScopeWriteChanges)},
	})
	if err := auth.AuthorizeRepoAccess(ctx, store, agentRW, privRepo, domain.RepoPermissionRead); err != nil {
		t.Fatalf("agent read on bound repo failed: %v", err)
	}
	if err := auth.AuthorizeRepoAccess(ctx, store, agentRW, privRepo, domain.RepoPermissionWrite); err != nil {
		t.Fatalf("agent write on bound repo failed: %v", err)
	}
	if err := auth.AuthorizeRepoAccess(ctx, store, agentRW, privRepo, domain.RepoPermissionMaintain); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("agent maintain err = %v, want ErrForbidden", err)
	}
	if auth.CanAdministerRepo(ctx, store, agentRW, privRepo) {
		t.Fatal("agent must never administer repo")
	}
	// Agent cannot access ANY other repo, even a public one!
	if err := auth.AuthorizeRepoAccess(ctx, store, agentRW, pubRepo, domain.RepoPermissionRead); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("agent cross-repo read on public repo err = %v, want ErrForbidden", err)
	}

	agentRO := auth.PrincipalFromAgent(&domain.TokenClaims{
		TokenKind: domain.TokenKindAgentCapability,
		RepoID:    privRepo.ID,
		Scopes:    []string{string(domain.ScopeReadRepo)},
	})
	if err := auth.AuthorizeRepoAccess(ctx, store, agentRO, privRepo, domain.RepoPermissionRead); err != nil {
		t.Fatalf("read-only agent read failed: %v", err)
	}
	if err := auth.AuthorizeRepoAccess(ctx, store, agentRO, privRepo, domain.RepoPermissionWrite); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("read-only agent write err = %v, want ErrForbidden", err)
	}

	// 8. Access store error fails closed; nil accessStore still denies private repo for non-owner.
	errStore := &stubRepoAccessStore{err: errors.New("db offline")}
	if err := auth.AuthorizeRepoAccess(ctx, errStore, memberP, privRepo, domain.RepoPermissionRead); err == nil {
		t.Fatal("expected store error to fail closed")
	}
	if err := auth.AuthorizeRepoAccess(ctx, nil, memberP, privRepo, domain.RepoPermissionRead); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("nil accessStore private read err = %v, want ErrForbidden", err)
	}
}

func TestAuthorizeRepoAccessSQLiteOrgsAndNestedTeams(t *testing.T) {
	ctx := context.Background()
	st := openAuthTestSQLite(t)
	now := domain.NowUTC()

	owner := &domain.User{ID: domain.MustNewID(), Username: "org-owner", Email: "o@verset.dev", DisplayName: "O", Role: domain.UserRoleMember, IsActive: true, CreatedAt: now, UpdatedAt: now}
	orgMaint := &domain.User{ID: domain.MustNewID(), Username: "org-maint", Email: "m@verset.dev", DisplayName: "M", Role: domain.UserRoleMember, IsActive: true, CreatedAt: now, UpdatedAt: now}
	subTeamUser := &domain.User{ID: domain.MustNewID(), Username: "sub-dev", Email: "s@verset.dev", DisplayName: "S", Role: domain.UserRoleMember, IsActive: true, CreatedAt: now, UpdatedAt: now}
	outsider := &domain.User{ID: domain.MustNewID(), Username: "outsider", Email: "x@verset.dev", DisplayName: "X", Role: domain.UserRoleMember, IsActive: true, CreatedAt: now, UpdatedAt: now}
	for _, u := range []*domain.User{owner, orgMaint, subTeamUser, outsider} {
		if err := st.CreateUser(ctx, u); err != nil {
			t.Fatalf("CreateUser(%s): %v", u.Username, err)
		}
	}

	org := &domain.Organization{
		OrgID:           domain.MustNewID(),
		Slug:            "acme",
		DisplayName:     "Acme Corp",
		PolicyJSON:      "{}",
		CreatedByUserID: owner.ID,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if err := st.CreateOrganization(ctx, org); err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}
	if err := st.UpsertOrgMember(ctx, &domain.OrgMember{OrgID: org.OrgID, UserID: owner.ID, Role: domain.OrgRoleOwner, CreatedAt: now}); err != nil {
		t.Fatalf("UpsertOrgMember(owner): %v", err)
	}
	if err := st.UpsertOrgMember(ctx, &domain.OrgMember{OrgID: org.OrgID, UserID: orgMaint.ID, Role: domain.OrgRoleMaintainer, CreatedAt: now}); err != nil {
		t.Fatalf("UpsertOrgMember(maint): %v", err)
	}

	parentTeam := &domain.Team{TeamID: domain.MustNewID(), OrgID: org.OrgID, Slug: "eng", Name: "Engineering", CreatedAt: now, UpdatedAt: now}
	childTeam := &domain.Team{TeamID: domain.MustNewID(), OrgID: org.OrgID, Slug: "backend", Name: "Backend", ParentTeamID: &parentTeam.TeamID, CreatedAt: now, UpdatedAt: now}
	if err := st.CreateTeam(ctx, parentTeam); err != nil {
		t.Fatalf("CreateTeam(parent): %v", err)
	}
	if err := st.CreateTeam(ctx, childTeam); err != nil {
		t.Fatalf("CreateTeam(child): %v", err)
	}
	if err := st.UpsertTeamMember(ctx, &domain.TeamMember{TeamID: childTeam.TeamID, UserID: subTeamUser.ID, Role: domain.TeamRoleMember, CreatedAt: now}); err != nil {
		t.Fatalf("UpsertTeamMember: %v", err)
	}

	repoID := domain.MustNewID()
	orgRepo := &domain.Repository{
		ID:               repoID,
		OwnerID:          owner.ID,
		OwnerSlug:        "acme",
		Name:             "payments",
		Visibility:       domain.VisibilityPrivate,
		DefaultBranch:    "main",
		StorageRelPath:   "repos/" + repoID,
		PolicyJSON:       "{}",
		MirrorAuthKind:   domain.MirrorAuthNone,
		MirrorLastStatus: domain.MirrorSyncNever,
		OrgID:            &org.OrgID,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	if err := st.CreateRepository(ctx, orgRepo); err != nil {
		t.Fatalf("CreateRepository: %v", err)
	}
	// Grant parent team Write permission; child team member inherits it via recursive CTE.
	if err := st.UpsertRepoTeamAccess(ctx, &domain.RepoTeamAccess{
		RepoID:     orgRepo.ID,
		TeamID:     parentTeam.TeamID,
		Permission: domain.RepoPermissionWrite,
		CreatedAt:  now,
		UpdatedAt:  now,
	}); err != nil {
		t.Fatalf("UpsertRepoTeamAccess: %v", err)
	}

	// Sub-team user inherits Write, cannot Maintain.
	subP := auth.PrincipalFromHuman(subTeamUser, nil)
	if err := auth.AuthorizeRepoAccess(ctx, st, subP, orgRepo, domain.RepoPermissionWrite); err != nil {
		t.Fatalf("nested sub-team member write failed: %v", err)
	}
	if err := auth.AuthorizeRepoAccess(ctx, st, subP, orgRepo, domain.RepoPermissionMaintain); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("nested sub-team member maintain err = %v, want ErrForbidden", err)
	}
	if perm, err := auth.EffectiveRepoPermission(ctx, st, subP, orgRepo); err != nil || perm != domain.RepoPermissionWrite {
		t.Fatalf("EffectiveRepoPermission(subTeamUser) = (%q, %v), want write", perm, err)
	}

	// Org maintainer receives Maintain, not Admin.
	maintP := auth.PrincipalFromHuman(orgMaint, nil)
	if err := auth.AuthorizeRepoAccess(ctx, st, maintP, orgRepo, domain.RepoPermissionMaintain); err != nil {
		t.Fatalf("org maintainer maintain failed: %v", err)
	}
	if auth.CanAdministerRepo(ctx, st, maintP, orgRepo) {
		t.Fatal("org maintainer should not satisfy CanAdministerRepo")
	}

	// Outsider is completely blocked on private org repo.
	outsiderP := auth.PrincipalFromHuman(outsider, nil)
	if err := auth.AuthorizeRepoAccess(ctx, st, outsiderP, orgRepo, domain.RepoPermissionRead); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("outsider read on private org repo err = %v, want ErrForbidden", err)
	}
}
