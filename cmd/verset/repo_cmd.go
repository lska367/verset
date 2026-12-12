package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/verset-dev/verset/internal/domain"
	"github.com/verset-dev/verset/internal/store/sqlite"
	"github.com/verset-dev/verset/internal/vcs/gitgw"
	"github.com/verset-dev/verset/internal/vcs/jjengine"
	"github.com/verset-dev/verset/internal/vcs/mirror"
)

func runRepo(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		printRepoUsage(stdout)
		return nil
	}
	switch args[0] {
	case "-h", "--help", "help":
		printRepoUsage(stdout)
		return nil
	case "init":
		return runRepoInit(ctx, args[1:], stdout, stderr)
	default:
		printRepoUsage(stderr)
		return fmt.Errorf("unknown repo subcommand %q", args[0])
	}
}

func printRepoUsage(w io.Writer) {
	fmt.Fprint(w, `Usage:
  verset repo init [flags]    Create repository metadata and initialize bare Git + jj storage
`)
}

func runRepoInit(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("repo init", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		ownerSlug         = fs.String("owner", "", "Repository owner slug (defaults to --owner-user)")
		name              = fs.String("name", "", "Repository name (required)")
		ownerUserRef      = fs.String("owner-user", "", "Owning user username or UUIDv7 (defaults to --owner or local-operator)")
		defaultBranch     = fs.String("default-branch", "main", "Default trunk branch name")
		visibilityStr     = fs.String("visibility", string(domain.VisibilityPrivate), "Repository visibility: public, internal, or private")
		mirrorURL         = fs.String("mirror-url", "", "Optional upstream Git mirror URL")
		mirrorIntervalSec = fs.Int("mirror-interval-sec", 0, "Mirror polling interval in seconds (0 uses server default or disables)")
		mirrorAuthKindStr = fs.String("mirror-auth-kind", string(domain.MirrorAuthNone), "Mirror auth kind: none, https_token_env, or ssh_key_path")
		mirrorAuthRef     = fs.String("mirror-auth-ref", "", "Mirror credential env var name or SSH key path")
		bootstrap         = fs.Bool("bootstrap", true, "Auto-create missing owner user record")
		jsonOut           = fs.Bool("json", false, "Emit structured JSON output")
	)

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected arguments: %v", fs.Args())
	}

	repoName := strings.TrimSpace(*name)
	if repoName == "" {
		return fmt.Errorf("%w: --name is required", domain.ErrInvalidInput)
	}
	owner := strings.TrimSpace(*ownerSlug)
	userRef := strings.TrimSpace(*ownerUserRef)
	if owner == "" && userRef == "" {
		owner = "local-operator"
		userRef = "local-operator"
	} else if owner == "" {
		owner = userRef
	} else if userRef == "" {
		userRef = owner
	}

	vis := domain.RepoVisibility(strings.TrimSpace(*visibilityStr))
	if !vis.Valid() {
		return fmt.Errorf("%w: invalid --visibility %q", domain.ErrInvalidInput, *visibilityStr)
	}
	authKind := domain.MirrorAuthKind(strings.TrimSpace(*mirrorAuthKindStr))
	if !authKind.Valid() {
		return fmt.Errorf("%w: invalid --mirror-auth-kind %q", domain.ErrInvalidInput, *mirrorAuthKindStr)
	}
	if *mirrorIntervalSec < 0 {
		return fmt.Errorf("%w: --mirror-interval-sec must be >= 0", domain.ErrInvalidInput)
	}

	cfg, store, err := openAndMigrateStore(ctx)
	if err != nil {
		return err
	}
	defer func() {
		_ = store.Close()
	}()

	user, err := resolveOrBootstrapOperator(ctx, store, userRef, *bootstrap)
	if err != nil {
		return err
	}
	if domain.ValidateUUIDv7(owner) && owner == user.ID {
		owner = user.Username
	}

	exePath, _ := os.Executable()
	engine, err := jjengine.NewEngine(ctx, cfg, store, jjengine.WithHookBinary(exePath))
	if err != nil {
		return err
	}

	now := domain.NowUTC()
	repoID := domain.MustNewID()
	var upstreamPtr *string
	mirrorEnabled := false
	if u := strings.TrimSpace(*mirrorURL); u != "" {
		upstreamPtr = &u
		mirrorEnabled = true
	}
	var authRefPtr *string
	if ref := strings.TrimSpace(*mirrorAuthRef); ref != "" {
		authRefPtr = &ref
	}

	branch := strings.TrimSpace(*defaultBranch)
	if branch == "" {
		branch = "main"
	}

	repo := &domain.Repository{
		ID:                repoID,
		OwnerID:           user.ID,
		OwnerSlug:         owner,
		Name:              repoName,
		Description:       "",
		Visibility:        vis,
		DefaultBranch:     branch,
		StorageRelPath:    "repos/" + repoID,
		AgentsMDCached:    "",
		PolicyJSON:        "{}",
		MirrorEnabled:     mirrorEnabled,
		MirrorUpstreamURL: upstreamPtr,
		MirrorAuthKind:    authKind,
		MirrorAuthRef:     authRefPtr,
		MirrorIntervalSec: *mirrorIntervalSec,
		MirrorLastStatus:  domain.MirrorSyncNever,
		CreatedAt:         now,
		UpdatedAt:         now,
	}

	if err := store.CreateRepository(ctx, repo); err != nil {
		return err
	}
	if err := engine.InitRepo(ctx, repo.ID, branch); err != nil {
		return err
	}

	if *jsonOut {
		return json.NewEncoder(stdout).Encode(map[string]any{
			"repo_id":             repo.ID,
			"slug":                repo.Slug(),
			"owner_id":            repo.OwnerID,
			"owner_slug":          repo.OwnerSlug,
			"name":                repo.Name,
			"default_branch":      repo.DefaultBranch,
			"visibility":          repo.Visibility,
			"storage_rel_path":    repo.StorageRelPath,
			"mirror_enabled":      repo.MirrorEnabled,
			"mirror_upstream_url": repo.MirrorUpstreamURL,
			"mirror_interval_sec": repo.MirrorIntervalSec,
		})
	}

	fmt.Fprintf(stdout, "repo_id:        %s\n", repo.ID)
	fmt.Fprintf(stdout, "slug:           %s\n", repo.Slug())
	fmt.Fprintf(stdout, "default_branch: %s\n", repo.DefaultBranch)
	fmt.Fprintf(stdout, "visibility:     %s\n", repo.Visibility)
	fmt.Fprintf(stdout, "storage_path:   %s\n", repo.StorageRelPath)
	fmt.Fprintf(stdout, "mirror_enabled: %t\n", repo.MirrorEnabled)
	return nil
}

func runMirror(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		printMirrorUsage(stdout)
		return nil
	}
	switch args[0] {
	case "-h", "--help", "help":
		printMirrorUsage(stdout)
		return nil
	case "sync":
		return runMirrorSync(ctx, args[1:], stdout, stderr)
	default:
		printMirrorUsage(stderr)
		return fmt.Errorf("unknown mirror subcommand %q", args[0])
	}
}

func printMirrorUsage(w io.Writer) {
	fmt.Fprint(w, `Usage:
  verset mirror sync [--repo-id <uuidv7> | --repo <owner/name>]
`)
}

func runMirrorSync(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("mirror sync", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		repoIDFlag = fs.String("repo-id", "", "Repository UUIDv7")
		repoSlug   = fs.String("repo", "", "Repository slug in owner/name form")
	)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}

	repoRef := strings.TrimSpace(*repoIDFlag)
	slugRef := strings.TrimSpace(*repoSlug)
	if repoRef == "" && slugRef == "" && fs.NArg() == 1 {
		arg := strings.TrimSpace(fs.Arg(0))
		if domain.ValidateUUIDv7(arg) {
			repoRef = arg
		} else {
			slugRef = arg
		}
	} else if fs.NArg() > 0 {
		return fmt.Errorf("unexpected arguments: %v", fs.Args())
	}

	if repoRef == "" && slugRef == "" {
		return fmt.Errorf("%w: either --repo-id or --repo is required", domain.ErrInvalidInput)
	}

	cfg, store, err := openAndMigrateStore(ctx)
	if err != nil {
		return err
	}
	defer func() {
		_ = store.Close()
	}()

	repo, err := lookupRepository(ctx, store, repoRef, slugRef)
	if err != nil {
		return err
	}

	exePath, _ := os.Executable()
	engine, err := jjengine.NewEngine(ctx, cfg, store, jjengine.WithHookBinary(exePath))
	if err != nil {
		return err
	}

	syncer := mirror.NewSyncer(cfg, store, engine)
	res, syncErr := syncer.SyncRepo(ctx, repo.ID)
	if res != nil {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(res)
	}
	return syncErr
}

func lookupRepository(ctx context.Context, store *sqlite.Store, repoID, repoSlug string) (*domain.Repository, error) {
	if repoID != "" {
		if !domain.ValidateUUIDv7(repoID) {
			return nil, fmt.Errorf("%w: invalid --repo-id %q", domain.ErrInvalidInput, repoID)
		}
		return store.GetRepositoryByID(ctx, repoID)
	}
	owner, name, ok := strings.Cut(repoSlug, "/")
	if !ok || strings.TrimSpace(owner) == "" || strings.TrimSpace(name) == "" {
		return nil, fmt.Errorf("%w: --repo must have form owner/name, got %q", domain.ErrInvalidInput, repoSlug)
	}
	return store.GetRepositoryBySlug(ctx, strings.TrimSpace(owner), strings.TrimSpace(name))
}

func runInternalHook(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		if len(args) > 0 && (args[0] == "-h" || args[0] == "--help") {
			fmt.Fprintln(stdout, "Usage: verset internal-hook <pre-receive|proc-receive|post-receive>")
			return nil
		}
		err := errors.New("usage: verset internal-hook <pre-receive|proc-receive|post-receive>")
		fmt.Fprintln(stderr, err.Error())
		return err
	}
	return gitgw.RunInternalHook(ctx, args[0], args[1:], stdin, stdout, stderr)
}
