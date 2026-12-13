package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/lska367/verset/internal/auth"
	"github.com/lska367/verset/internal/config"
	"github.com/lska367/verset/internal/domain"
	"github.com/lska367/verset/internal/store/sqlite"
	"github.com/lska367/verset/internal/vcs/jjengine"
)

func runToken(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		printTokenUsage(stdout)
		return nil
	}
	switch args[0] {
	case "-h", "--help", "help":
		printTokenUsage(stdout)
		return nil
	case "mint":
		return runTokenMint(ctx, args[1:], stdout, stderr)
	case "revoke":
		return runTokenRevoke(ctx, args[1:], stdout, stderr)
	default:
		printTokenUsage(stderr)
		return fmt.Errorf("unknown token subcommand %q", args[0])
	}
}

func printTokenUsage(w io.Writer) {
	fmt.Fprint(w, `Usage:
  verset token mint [flags]     Bootstrap identities if needed and mint a vsc_ or vsp_ token
  verset token revoke [flags]   Revoke an issued token by UUIDv7
`)
}

func runTokenMint(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("token mint", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		kindStr        = fs.String("kind", string(domain.TokenKindAgentCapability), "Token kind: agent_capability or human_cli_pat")
		operatorRef    = fs.String("operator", "local-operator", "Operator username or UUIDv7")
		agentRef       = fs.String("agent", "local-agent", "Agent identity slug or UUIDv7 (agent_capability only)")
		repoRef        = fs.String("repo", "", "Repository owner/name slug or UUIDv7 (defaults to <operator>/sandbox for agent_capability)")
		intentID       = fs.String("intent", "", "Optional intent UUIDv7")
		scopesCSV      = fs.String("scopes", "", "Comma-separated capability scopes (default: read:repo,write:changes)")
		writeGlobsCSV  = fs.String("write-globs", "", "Comma-separated allowed write path globs (default: **)")
		denyGlobsCSV   = fs.String("deny-globs", "", "Comma-separated denied path globs (default: system protected globs)")
		ttlStr         = fs.String("ttl", "", "Optional token TTL duration (e.g. 4h, 24h)")
		maxTokens      = fs.Int64("max-tokens", -1, "Optional token budget limit (-1 for unlimited)")
		maxVerifyRuns  = fs.Int("max-verification-runs", -1, "Optional verification run limit (-1 for unlimited)")
		bootstrap      = fs.Bool("bootstrap", true, "Auto-create missing operator, agent identity, or repository records")
		jsonOut        = fs.Bool("json", false, "Emit structured JSON output")
	)

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}

	kind := domain.TokenKind(strings.TrimSpace(*kindStr))
	if !kind.Valid() {
		return fmt.Errorf("%w: invalid --kind %q", domain.ErrInvalidInput, *kindStr)
	}

	var ttl time.Duration
	if strings.TrimSpace(*ttlStr) != "" {
		parsed, err := time.ParseDuration(strings.TrimSpace(*ttlStr))
		if err != nil {
			return fmt.Errorf("invalid --ttl %q: %w", *ttlStr, err)
		}
		ttl = parsed
	}

	cfg, store, err := openAndMigrateStore(ctx)
	if err != nil {
		return err
	}
	defer func() {
		_ = store.Close()
	}()

	user, err := resolveOrBootstrapOperator(ctx, store, strings.TrimSpace(*operatorRef), *bootstrap)
	if err != nil {
		return err
	}

	var (
		agentID *string
		repoID  *string
	)
	if kind == domain.TokenKindAgentCapability {
		agent, err := resolveOrBootstrapAgent(ctx, store, user.ID, strings.TrimSpace(*agentRef), *bootstrap)
		if err != nil {
			return err
		}
		agentID = &agent.ID

		effRepo := strings.TrimSpace(*repoRef)
		if effRepo == "" {
			effRepo = user.Username + "/sandbox"
		}
		repo, err := resolveOrBootstrapRepo(ctx, cfg, store, user, effRepo, *bootstrap)
		if err != nil {
			return err
		}
		repoID = &repo.ID
	} else if strings.TrimSpace(*repoRef) != "" {
		repo, err := resolveOrBootstrapRepo(ctx, cfg, store, user, strings.TrimSpace(*repoRef), *bootstrap)
		if err != nil {
			return err
		}
		repoID = &repo.ID
	}

	var intentPtr *string
	if v := strings.TrimSpace(*intentID); v != "" {
		intentPtr = &v
	}

	var scopes []domain.Scope
	if strings.TrimSpace(*scopesCSV) != "" {
		for _, item := range splitCSV(*scopesCSV) {
			scopes = append(scopes, domain.Scope(item))
		}
	}

	var writeGlobs []string
	if flagWasSet(fs, "write-globs") {
		writeGlobs = splitCSV(*writeGlobsCSV)
	}
	var denyGlobs []string
	if flagWasSet(fs, "deny-globs") {
		denyGlobs = splitCSV(*denyGlobsCSV)
	}

	var maxTokPtr *int64
	if *maxTokens >= 0 {
		v := *maxTokens
		maxTokPtr = &v
	}
	var maxVerifyPtr *int
	if *maxVerifyRuns >= 0 {
		v := *maxVerifyRuns
		maxVerifyPtr = &v
	}

	svc := auth.NewTokenServiceFromStore(store)
	res, err := svc.MintCapabilityToken(ctx, auth.MintTokenRequest{
		TokenKind:           kind,
		OperatorID:          user.ID,
		AgentIdentityID:     agentID,
		RepoID:              repoID,
		IntentID:            intentPtr,
		Scopes:              scopes,
		WritePathGlobs:      writeGlobs,
		DenyPathGlobs:       denyGlobs,
		MaxTokens:           maxTokPtr,
		MaxVerificationRuns: maxVerifyPtr,
		TTL:                 ttl,
	})
	if err != nil {
		return err
	}

	if *jsonOut {
		return json.NewEncoder(stdout).Encode(map[string]any{
			"token_id":          res.Token.ID,
			"token_kind":        res.Token.TokenKind,
			"token_hint":        res.Token.TokenHint,
			"plaintext_token":   res.PlaintextToken,
			"operator_id":       res.Token.OperatorID,
			"agent_identity_id": res.Token.AgentIdentityID,
			"repo_id":           res.Token.RepoID,
			"intent_id":         res.Token.IntentID,
			"expires_at":        res.Token.ExpiresAt,
		})
	}

	fmt.Fprintf(stdout, "token_id:   %s\n", res.Token.ID)
	fmt.Fprintf(stdout, "token_kind: %s\n", res.Token.TokenKind)
	fmt.Fprintf(stdout, "token_hint: %s\n", res.Token.TokenHint)
	fmt.Fprintf(stdout, "operator:   %s (%s)\n", user.Username, res.Token.OperatorID)
	if res.Token.AgentIdentityID != nil {
		fmt.Fprintf(stdout, "agent_id:   %s\n", *res.Token.AgentIdentityID)
	}
	if res.Token.RepoID != nil {
		fmt.Fprintf(stdout, "repo_id:    %s\n", *res.Token.RepoID)
	}
	fmt.Fprintf(stdout, "expires_at: %s\n", res.Token.ExpiresAt)
	fmt.Fprintf(stdout, "token:      %s\n", res.PlaintextToken)
	return nil
}

func runTokenRevoke(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("token revoke", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		tokenID  = fs.String("id", "", "Capability token UUIDv7 to revoke")
		actorRef = fs.String("actor", "", "Optional actor username or UUIDv7 (defaults to token owner)")
	)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}

	id := strings.TrimSpace(*tokenID)
	if id == "" && fs.NArg() == 1 {
		id = strings.TrimSpace(fs.Arg(0))
	}
	if !domain.ValidateUUIDv7(id) {
		return fmt.Errorf("%w: valid token --id UUIDv7 is required", domain.ErrInvalidInput)
	}

	_, store, err := openAndMigrateStore(ctx)
	if err != nil {
		return err
	}
	defer func() {
		_ = store.Close()
	}()

	actorID := strings.TrimSpace(*actorRef)
	if actorID == "" {
		tok, err := store.GetTokenByID(ctx, id)
		if err != nil {
			return err
		}
		actorID = tok.OperatorID
	} else if !domain.ValidateUUIDv7(actorID) {
		u, err := store.GetUserByUsername(ctx, actorID)
		if err != nil {
			return err
		}
		actorID = u.ID
	}

	svc := auth.NewTokenServiceFromStore(store)
	if err := svc.RevokeToken(ctx, actorID, id, auth.AuditMeta{}); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "revoked token %s\n", id)
	return nil
}

func resolveOrBootstrapOperator(ctx context.Context, store *sqlite.Store, ref string, bootstrap bool) (*domain.User, error) {
	if ref == "" {
		return nil, fmt.Errorf("%w: operator reference is required", domain.ErrInvalidInput)
	}
	if domain.ValidateUUIDv7(ref) {
		return store.GetUserByID(ctx, ref)
	}
	u, err := store.GetUserByUsername(ctx, ref)
	if err == nil {
		return u, nil
	}
	if !errors.Is(err, domain.ErrNotFound) || !bootstrap {
		return nil, err
	}

	now := domain.NowUTC()
	u = &domain.User{
		ID:                domain.MustNewID(),
		Username:          ref,
		Email:             ref + "@verset.local",
		DisplayName:       ref,
		Role:              domain.UserRoleAdmin,
		IsActive:          true,
		SSHPublicKeysJSON: "[]",
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	if err := store.CreateUser(ctx, u); err != nil {
		return nil, err
	}
	return u, nil
}

func resolveOrBootstrapAgent(ctx context.Context, store *sqlite.Store, ownerUserID, ref string, bootstrap bool) (*domain.AgentIdentity, error) {
	if ref == "" {
		return nil, fmt.Errorf("%w: agent reference is required", domain.ErrInvalidInput)
	}
	if domain.ValidateUUIDv7(ref) {
		return store.GetAgentIdentityByID(ctx, ref)
	}
	a, err := store.GetAgentIdentityBySlug(ctx, ref)
	if err == nil {
		return a, nil
	}
	if !errors.Is(err, domain.ErrNotFound) || !bootstrap {
		return nil, err
	}

	now := domain.NowUTC()
	a = &domain.AgentIdentity{
		ID:            domain.MustNewID(),
		OwnerUserID:   &ownerUserID,
		Slug:          ref,
		DisplayName:   ref,
		AgentKind:     domain.AgentKindLocalCLI,
		RuntimeFamily: "cli",
		AgentCardJSON: "{}",
		IsActive:      true,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if err := store.CreateAgentIdentity(ctx, a); err != nil {
		return nil, err
	}
	return a, nil
}

func resolveOrBootstrapRepo(ctx context.Context, cfg *config.Config, store *sqlite.Store, owner *domain.User, ref string, bootstrap bool) (*domain.Repository, error) {
	if domain.ValidateUUIDv7(ref) {
		r, err := store.GetRepositoryByID(ctx, ref)
		if err != nil {
			return nil, err
		}
		if bootstrap {
			if err := ensureRepoStorageOnDisk(ctx, cfg, store, r); err != nil {
				return nil, err
			}
		}
		return r, nil
	}
	ownerSlug, name, ok := strings.Cut(ref, "/")
	if !ok {
		ownerSlug = owner.Username
		name = ref
	}
	ownerSlug = strings.TrimSpace(ownerSlug)
	name = strings.TrimSpace(name)
	if ownerSlug == "" || name == "" {
		return nil, fmt.Errorf("%w: invalid repository slug %q", domain.ErrInvalidInput, ref)
	}
	r, err := store.GetRepositoryBySlug(ctx, ownerSlug, name)
	if err == nil {
		if bootstrap {
			if err := ensureRepoStorageOnDisk(ctx, cfg, store, r); err != nil {
				return nil, err
			}
		}
		return r, nil
	}
	if !errors.Is(err, domain.ErrNotFound) || !bootstrap {
		return nil, err
	}

	now := domain.NowUTC()
	repoID := domain.MustNewID()
	r = &domain.Repository{
		ID:                repoID,
		OwnerID:           owner.ID,
		OwnerSlug:         ownerSlug,
		Name:              name,
		Description:       "Bootstrapped local repository",
		Visibility:        domain.VisibilityPrivate,
		DefaultBranch:     "main",
		StorageRelPath:    "repos/" + repoID,
		AgentsMDCached:    "",
		PolicyJSON:        "{}",
		MirrorAuthKind:    domain.MirrorAuthNone,
		MirrorIntervalSec: 0,
		MirrorLastStatus:  domain.MirrorSyncNever,
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	if err := store.CreateRepository(ctx, r); err != nil {
		return nil, err
	}
	if err := ensureRepoStorageOnDisk(ctx, cfg, store, r); err != nil {
		// Roll back the freshly inserted metadata row so bootstrap never leaves an orphaned DB record without on-disk VCS storage.
		_ = store.DeleteRepository(ctx, r.ID)
		return nil, fmt.Errorf("bootstrap repository storage: %w", err)
	}
	return r, nil
}

func ensureRepoStorageOnDisk(ctx context.Context, cfg *config.Config, store *sqlite.Store, repo *domain.Repository) error {
	if cfg == nil || repo == nil {
		return nil
	}
	repoBase := filepath.Join(cfg.ReposDir(), repo.ID)
	gitHead := filepath.Join(repoBase, "repo.git", "HEAD")
	jjDir := filepath.Join(repoBase, "jj", ".jj")
	_, gitErr := os.Stat(gitHead)
	_, jjErr := os.Stat(jjDir)
	if gitErr == nil && jjErr == nil {
		return nil
	}

	exePath, _ := os.Executable()
	engine, err := jjengine.NewEngine(ctx, cfg, store, jjengine.WithHookBinary(exePath))
	if err != nil {
		return err
	}
	branch := strings.TrimSpace(repo.DefaultBranch)
	if branch == "" {
		branch = "main"
	}
	return engine.InitRepo(ctx, repo.ID, branch)
}

func splitCSV(raw string) []string {
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func flagWasSet(fs *flag.FlagSet, name string) bool {
	found := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == name {
			found = true
		}
	})
	return found
}
