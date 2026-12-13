package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"runtime"

	"github.com/lska367/verset/internal/config"
	"github.com/lska367/verset/internal/store/sqlite"
)

var (
	// Version and Commit may be overridden at link time via -ldflags.
	Version = "v0.1.0-dev"
	Commit  = "none"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printUsage(stdout)
		return 0
	}

	switch args[0] {
	case "-h", "--help", "help":
		printUsage(stdout)
		return 0
	case "version":
		fmt.Fprintf(stdout, "verset %s (commit=%s, %s, %s/%s)\n",
			Version, Commit, runtime.Version(), runtime.GOOS, runtime.GOARCH)
		return 0
	case "serve":
		if err := runServe(context.Background(), args[1:], stdout, stderr); err != nil {
			fmt.Fprintf(stderr, "verset serve: %v\n", err)
			return 1
		}
		return 0
	case "migrate":
		if err := runMigrate(context.Background(), args[1:], stdout, stderr); err != nil {
			fmt.Fprintf(stderr, "verset migrate: %v\n", err)
			return 1
		}
		return 0
	case "repo":
		if err := runRepo(context.Background(), args[1:], stdout, stderr); err != nil {
			fmt.Fprintf(stderr, "verset repo: %v\n", err)
			return 1
		}
		return 0
	case "mirror":
		if err := runMirror(context.Background(), args[1:], stdout, stderr); err != nil {
			fmt.Fprintf(stderr, "verset mirror: %v\n", err)
			return 1
		}
		return 0
	case "token":
		if err := runToken(context.Background(), args[1:], stdout, stderr); err != nil {
			fmt.Fprintf(stderr, "verset token: %v\n", err)
			return 1
		}
		return 0
	case "gc":
		if err := runGC(context.Background(), args[1:], stdout, stderr); err != nil {
			fmt.Fprintf(stderr, "verset gc: %v\n", err)
			return 1
		}
		return 0
	case "user":
		if err := runUser(context.Background(), args[1:], stdout, stderr); err != nil {
			fmt.Fprintf(stderr, "verset user: %v\n", err)
			return 1
		}
		return 0
	case "ssh-key":
		if err := runSSHKey(context.Background(), args[1:], stdout, stderr); err != nil {
			fmt.Fprintf(stderr, "verset ssh-key: %v\n", err)
			return 1
		}
		return 0
	case "mcp":
		if err := runMCP(context.Background(), args[1:], stdout, stderr); err != nil {
			fmt.Fprintf(stderr, "verset mcp: %v\n", err)
			return 1
		}
		return 0
	case "stack":
		if err := runStack(context.Background(), args[1:], stdout, stderr); err != nil {
			fmt.Fprintf(stderr, "verset stack: %v\n", err)
			return 1
		}
		return 0
	case "intent":
		if err := runIntent(context.Background(), args[1:], stdout, stderr); err != nil {
			fmt.Fprintf(stderr, "verset intent: %v\n", err)
			return 1
		}
		return 0
	case "verify":
		if err := runVerify(context.Background(), args[1:], stdout, stderr); err != nil {
			fmt.Fprintf(stderr, "verset verify: %v\n", err)
			return 1
		}
		return 0
	case "release":
		if err := runRelease(context.Background(), args[1:], stdout, stderr); err != nil {
			fmt.Fprintf(stderr, "verset release: %v\n", err)
			return 1
		}
		return 0
	case "internal-hook":
		if err := runInternalHook(context.Background(), args[1:], os.Stdin, stdout, stderr); err != nil {
			return 1
		}
		return 0
	default:
		fmt.Fprintf(stderr, "verset: unknown subcommand %q\n\n", args[0])
		printUsage(stderr)
		return 2
	}
}

func printUsage(w io.Writer) {
	fmt.Fprint(w, `Verset — AI-Native Code Hosting & Collaboration Control Plane

Usage:
  verset <command> [flags]

Commands:
  serve          Start the Verset HTTP, Git Smart HTTP/SSH, and mirror services
  migrate        Apply embedded SQLite database migrations and print schema version
  repo           Initialize and manage local Verset repositories
  mirror         Synchronize upstream Git mirror repositories
  token          Manage local capability tokens (vsc_*) and human CLI PATs (vsp_*)
  gc             Garbage-collect unreferenced content-addressed storage blobs
  user           Create, list, update passwords for, and delete local users
  ssh-key        Add, list, and remove user SSH public keys
  mcp            Serve the zero-trust MCP server over stdio for local AI agents
  stack          Manage ChangeStacks via the Verset REST API
  intent         Manage Intents and HITL-1 plan decisions via the Verset REST API
  verify         Trigger verification runs and inspect DSSE attestations via API
  release        List, create, and lock immutable releases via the Verset REST API
  internal-hook  Execute server-side Git hook RPC (invoked by bare repo hooks)
  version        Print Verset and Go toolchain version information
  help           Show this help message
`)
}

func openAndMigrateStore(ctx context.Context) (*config.Config, *sqlite.Store, error) {
	cfg, err := config.LoadFromEnv()
	if err != nil {
		return nil, nil, err
	}
	if err := cfg.EnsureDataDirs(); err != nil {
		return nil, nil, err
	}
	store, err := sqlite.Open(ctx, cfg)
	if err != nil {
		return nil, nil, err
	}
	if err := store.Migrate(ctx); err != nil {
		_ = store.Close()
		return nil, nil, err
	}
	return cfg, store, nil
}

func runMigrate(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	for _, a := range args {
		if a == "-h" || a == "--help" {
			fmt.Fprintln(stdout, "Usage: verset migrate")
			return nil
		}
		return fmt.Errorf("unexpected argument %q", a)
	}

	cfg, store, err := openAndMigrateStore(ctx)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := store.Close(); closeErr != nil {
			fmt.Fprintf(stderr, "close store: %v\n", closeErr)
		}
	}()

	ver, err := store.SchemaVersion(ctx)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "migrated %s (schema_version=%d)\n", cfg.DBPath(), ver)
	return nil
}
