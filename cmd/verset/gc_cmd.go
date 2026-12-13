package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/lska367/verset/internal/domain"
	"github.com/lska367/verset/internal/store/sqlite"
)

func runGC(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		printGCUsage(stdout)
		return nil
	}
	switch args[0] {
	case "-h", "--help", "help":
		printGCUsage(stdout)
		return nil
	case "blobs":
		return runGCBlobs(ctx, args[1:], stdout, stderr)
	default:
		printGCUsage(stderr)
		return fmt.Errorf("unknown gc subcommand %q", args[0])
	}
}

func printGCUsage(w io.Writer) {
	fmt.Fprint(w, `Usage:
  verset gc blobs [flags]    Garbage-collect unreferenced content-addressed blobs

Flags:
  --grace-sec <seconds>      Minimum blob age in seconds before deletion (default: 3600)
  --dry-run                  Scan and report unreferenced blobs without deleting files
  --json                     Emit structured JSON output
`)
}

type blobGCReport struct {
	DryRun           bool  `json:"dry_run"`
	GraceSec         int   `json:"grace_sec"`
	Scanned          int   `json:"scanned"`
	Unreferenced     int   `json:"unreferenced"`
	Eligible         int   `json:"eligible"`
	Deleted          int   `json:"deleted"`
	BytesReclaimed   int64 `json:"bytes_reclaimed"`
	BytesReclaimable int64 `json:"bytes_reclaimable"`
}

type scannedBlobFile struct {
	path         string
	size         int64
	unreferenced bool
	eligible     bool
}

func runGCBlobs(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	flagSet := flag.NewFlagSet("gc blobs", flag.ContinueOnError)
	flagSet.SetOutput(stderr)

	var (
		graceSec = flagSet.Int("grace-sec", 3600, "Minimum age in seconds before deleting unreferenced blobs")
		dryRun   = flagSet.Bool("dry-run", false, "Report unreferenced blobs without deleting")
		jsonOut  = flagSet.Bool("json", false, "Emit structured JSON output")
	)
	if err := flagSet.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flagSet.NArg() > 0 {
		return fmt.Errorf("unexpected arguments: %v", flagSet.Args())
	}
	if *graceSec < 0 {
		return fmt.Errorf("%w: --grace-sec must be >= 0", domain.ErrInvalidInput)
	}

	cfg, store, err := openAndMigrateStore(ctx)
	if err != nil {
		return err
	}
	defer func() {
		_ = store.Close()
	}()

	blobs, err := sqlite.NewBlobStore(cfg.DataDir)
	if err != nil {
		return err
	}

	refs, err := store.ReferencedBlobDigests(ctx)
	if err != nil {
		return err
	}

	gracePeriod := time.Duration(*graceSec) * time.Second
	cutoff := time.Now().Add(-gracePeriod)
	blobsRoot := filepath.Join(cfg.DataDir, "blobs", "sha256")

	var files []scannedBlobFile
	report := blobGCReport{
		DryRun:   *dryRun,
		GraceSec: *graceSec,
	}

	err = filepath.WalkDir(blobsRoot, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if errors.Is(walkErr, os.ErrNotExist) {
				return nil
			}
			return walkErr
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if d.IsDir() {
			return nil
		}
		name := d.Name()
		if !isSHA256HexString(name) {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}

		report.Scanned++
		_, referenced := refs[name]
		item := scannedBlobFile{
			path:         path,
			size:         info.Size(),
			unreferenced: !referenced,
		}
		if !referenced {
			report.Unreferenced++
			if gracePeriod == 0 || !info.ModTime().After(cutoff) {
				item.eligible = true
				report.Eligible++
				report.BytesReclaimable += info.Size()
			}
		}
		files = append(files, item)
		return nil
	})
	if err != nil {
		return fmt.Errorf("scan blobs: %w", err)
	}

	if !*dryRun {
		deleted, err := blobs.GCUnreferencedBlobs(ctx, store, gracePeriod)
		if err != nil {
			return err
		}
		report.Deleted = deleted
		var reclaimed int64
		for _, f := range files {
			if !f.unreferenced {
				continue
			}
			if _, statErr := os.Stat(f.path); errors.Is(statErr, os.ErrNotExist) {
				reclaimed += f.size
			}
		}
		report.BytesReclaimed = reclaimed
	}

	if *jsonOut {
		return json.NewEncoder(stdout).Encode(report)
	}

	if report.DryRun {
		fmt.Fprintf(stdout, "dry_run:           true\n")
		fmt.Fprintf(stdout, "scanned:           %d\n", report.Scanned)
		fmt.Fprintf(stdout, "unreferenced:      %d\n", report.Unreferenced)
		fmt.Fprintf(stdout, "eligible:          %d\n", report.Eligible)
		fmt.Fprintf(stdout, "deleted:           %d\n", report.Deleted)
		fmt.Fprintf(stdout, "bytes_reclaimable: %d\n", report.BytesReclaimable)
		fmt.Fprintf(stdout, "bytes_reclaimed:   %d\n", report.BytesReclaimed)
		return nil
	}

	fmt.Fprintf(stdout, "scanned:         %d\n", report.Scanned)
	fmt.Fprintf(stdout, "deleted:         %d\n", report.Deleted)
	fmt.Fprintf(stdout, "bytes_reclaimed: %d\n", report.BytesReclaimed)
	return nil
}

func isSHA256HexString(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}
