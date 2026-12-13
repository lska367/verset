package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/lska367/verset/internal/auth"
	"github.com/lska367/verset/internal/context/repomap"
	"github.com/lska367/verset/internal/domain"
	"github.com/lska367/verset/internal/store/sqlite"
	"github.com/lska367/verset/internal/vcs/jjengine"
	"github.com/lska367/verset/internal/verify"
)

func runMCP(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		printMCPUsage(stdout)
		return nil
	}
	switch args[0] {
	case "-h", "--help", "help":
		printMCPUsage(stdout)
		return nil
	case "stdio":
		return runMCPStdio(ctx, args[1:], stdout, stderr)
	default:
		printMCPUsage(stderr)
		return fmt.Errorf("unknown mcp subcommand %q", args[0])
	}
}

func printMCPUsage(w io.Writer) {
	fmt.Fprint(w, `Usage:
  verset mcp stdio [flags]    Serve the Verset zero-trust MCP server over stdin/stdout

Flags:
  --token <vsc_...>           Agent capability token (vsc_*)
  --token-env <VAR>           Environment variable holding the vsc_* token (default: VERSET_MCP_TOKEN)
`)
}

func runMCPStdio(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("mcp stdio", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		tokenFlag = fs.String("token", "", "Agent capability token (vsc_*)")
		tokenEnv  = fs.String("token-env", "VERSET_MCP_TOKEN", "Environment variable containing agent capability token (vsc_*)")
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

	rawToken := strings.TrimSpace(*tokenFlag)
	if rawToken == "" && strings.TrimSpace(*tokenEnv) != "" {
		rawToken = strings.TrimSpace(os.Getenv(strings.TrimSpace(*tokenEnv)))
	}
	if rawToken == "" {
		return fmt.Errorf("%w: agent capability token (vsc_*) is required via --token or $%s", domain.ErrTokenInvalid, strings.TrimSpace(*tokenEnv))
	}

	sigCtx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	cfg, store, err := openAndMigrateStore(sigCtx)
	if err != nil {
		return err
	}
	defer func() {
		_ = store.Close()
	}()

	blobs, err := sqlite.NewBlobStore(cfg.DataDir)
	if err != nil {
		return fmt.Errorf("init blob store: %w", err)
	}
	repomapSvc := repomap.NewService(cfg, store, blobs)

	exePath, _ := os.Executable()
	engine, err := jjengine.NewEngine(sigCtx, cfg, store,
		jjengine.WithHookBinary(exePath),
		jjengine.WithPostMutationHook(repomapSvc.RefreshAsync),
	)
	if err != nil {
		return fmt.Errorf("init jjengine: %w", err)
	}

	tokenSvc := auth.NewTokenServiceFromStore(store)
	attSigner, err := verify.LoadOrCreateAttestationSigner(cfg.EffectiveAttestationKeyPath())
	if err != nil {
		return fmt.Errorf("init attestation signer: %w", err)
	}

	verifyOrch := verify.NewOrchestrator(cfg, store, blobs, engine, nil,
		verify.WithTokenService(tokenSvc),
		verify.WithOrchestratorConfig(buildOrchestratorConfig(cfg, store, attSigner)),
	)
	defer func() {
		drainCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = verifyOrch.Shutdown(drainCtx)
	}()

	mcpSvc, err := newWiredMCPService(cfg, store, blobs, tokenSvc, engine, repomapSvc, verifyOrch)
	if err != nil {
		return fmt.Errorf("init mcp service: %w", err)
	}

	err = mcpSvc.RunStdio(sigCtx, rawToken)
	if err != nil && errors.Is(err, context.Canceled) && sigCtx.Err() != nil {
		return nil
	}
	return err
}
