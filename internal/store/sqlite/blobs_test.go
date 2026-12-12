package sqlite_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/verset-dev/verset/internal/domain"
	"github.com/verset-dev/verset/internal/store/sqlite"
)

func TestBlobStorePutOpenStatAndDeduplication(t *testing.T) {
	ctx := context.Background()
	_, cfg := openTestStore(t)

	bs, err := sqlite.NewBlobStoreFromConfig(cfg)
	if err != nil {
		t.Fatalf("NewBlobStoreFromConfig: %v", err)
	}

	payload := []byte("verset-trajectory-line-1\nverset-trajectory-line-2\n")
	sum := sha256.Sum256(payload)
	wantDigest := hex.EncodeToString(sum[:])

	digest, size, err := bs.PutBlob(ctx, bytes.NewReader(payload))
	if err != nil {
		t.Fatalf("PutBlob(1): %v", err)
	}
	if digest != wantDigest || size != int64(len(payload)) {
		t.Fatalf("PutBlob(1) = (%q, %d), want (%q, %d)", digest, size, wantDigest, len(payload))
	}

	// Verify canonical shard layout: $VERSET_DATA_DIR/blobs/sha256/<ab>/<cd>/<sha256>.
	expectedPath := filepath.Join(cfg.BlobsSHA256Dir(), wantDigest[0:2], wantDigest[2:4], wantDigest)
	if _, err := os.Stat(expectedPath); err != nil {
		t.Fatalf("expected sharded blob file %q: %v", expectedPath, err)
	}

	// Duplicate PutBlob succeeds cleanly via deduplication and leaves zero staging files.
	digest2, size2, err := bs.PutBlob(ctx, bytes.NewReader(payload))
	if err != nil || digest2 != wantDigest || size2 != size {
		t.Fatalf("PutBlob(2) = (%q, %d, %v)", digest2, size2, err)
	}
	tmpEntries, err := os.ReadDir(filepath.Join(cfg.TmpDir(), "uploads"))
	if err != nil {
		t.Fatalf("ReadDir tmp/uploads: %v", err)
	}
	if len(tmpEntries) != 0 {
		t.Fatalf("expected 0 leftover temp files, found %d", len(tmpEntries))
	}

	exists, statSize, err := bs.StatBlob(ctx, wantDigest)
	if err != nil || !exists || statSize != size {
		t.Fatalf("StatBlob = (%v, %d, %v)", exists, statSize, err)
	}

	rc, openSize, err := bs.OpenBlob(ctx, wantDigest)
	if err != nil {
		t.Fatalf("OpenBlob: %v", err)
	}
	defer rc.Close()
	if openSize != size {
		t.Fatalf("OpenBlob size = %d, want %d", openSize, size)
	}
	gotBytes, err := io.ReadAll(rc)
	if err != nil {
		t.Fatalf("io.ReadAll(OpenBlob): %v", err)
	}
	if !bytes.Equal(gotBytes, payload) {
		t.Fatalf("blob bytes mismatch: got %q, want %q", gotBytes, payload)
	}
}

func TestBlobStoreTamperDetectionAndValidation(t *testing.T) {
	ctx := context.Background()
	_, cfg := openTestStore(t)

	bs, err := sqlite.NewBlobStoreFromConfig(cfg)
	if err != nil {
		t.Fatalf("NewBlobStoreFromConfig: %v", err)
	}

	payload := []byte("immutable-verification-log-content")
	digest, _, err := bs.PutBlob(ctx, bytes.NewReader(payload))
	if err != nil {
		t.Fatalf("PutBlob: %v", err)
	}

	// Corrupt 1 byte on disk and verify OpenBlob detects tampering upon reading.
	blobFile := filepath.Join(cfg.BlobsSHA256Dir(), digest[0:2], digest[2:4], digest)
	if err := os.WriteFile(blobFile, []byte("tampered!-verification-log-content"), 0o640); err != nil {
		t.Fatalf("tamper blob file: %v", err)
	}

	rc, _, err := bs.OpenBlob(ctx, digest)
	if err != nil {
		t.Fatalf("OpenBlob(tampered) initial open error: %v", err)
	}
	defer rc.Close()
	_, readErr := io.ReadAll(rc)
	if !errors.Is(readErr, sqlite.ErrBlobCorrupted) {
		t.Fatalf("expected ErrBlobCorrupted on tampered blob, got: %v", readErr)
	}

	// Invalid / traversal digests rejected cleanly.
	badDigests := []string{
		"",
		"../etc/passwd",
		"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/../../x",
		"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
		"0123456789abcdef",
	}
	for _, d := range badDigests {
		if _, _, err := bs.OpenBlob(ctx, d); !errors.Is(err, domain.ErrInvalidInput) {
			t.Errorf("OpenBlob(%q) expected ErrInvalidInput, got: %v", d, err)
		}
		if _, _, err := bs.StatBlob(ctx, d); !errors.Is(err, domain.ErrInvalidInput) {
			t.Errorf("StatBlob(%q) expected ErrInvalidInput, got: %v", d, err)
		}
	}

	missingDigest := "ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff"
	if exists, _, err := bs.StatBlob(ctx, missingDigest); err != nil || exists {
		t.Fatalf("StatBlob(missing) = (%v, %v), want (false, nil)", exists, err)
	}
	if _, _, err := bs.OpenBlob(ctx, missingDigest); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("OpenBlob(missing) expected ErrNotFound, got: %v", err)
	}
}

func TestBlobStoreReferencedIndexAndGC(t *testing.T) {
	ctx := context.Background()
	st, cfg := openTestStore(t)
	fx := seedFixtures(t, st)
	ts := domain.NowUTC()

	bs, err := sqlite.NewBlobStoreFromConfig(cfg)
	if err != nil {
		t.Fatalf("NewBlobStoreFromConfig: %v", err)
	}

	putText := func(s string) (string, int64) {
		d, sz, err := bs.PutBlob(ctx, bytes.NewBufferString(s))
		if err != nil {
			t.Fatalf("PutBlob(%q): %v", s, err)
		}
		return d, sz
	}

	trajDigest, trajSize := putText("trajectory-jsonl")
	stdoutDigest, stdoutSize := putText("stdout-log")
	stderrDigest, stderrSize := putText("stderr-log")
	attestDigest, _ := putText("in-toto-dsse")
	artifactDigest, artifactSize := putText("screenshot-png")
	snapDigest, snapSize := putText("repomap-full-json")
	orphanDigest, _ := putText("unreferenced-orphan-blob")

	if err := st.CreateAgentRun(ctx, &domain.AgentRun{
		ID:                   domain.MustNewID(),
		RepoID:               fx.repo.ID,
		ChangeID:             &fx.change.ID,
		OperatorID:           fx.userAlice.ID,
		AgentIdentityID:      fx.agentCode.ID,
		Status:               domain.AgentRunCompleted,
		TrajectoryFormat:     domain.TrajectoryOTelGenAIJSONL,
		TrajectoryBlobSHA256: &trajDigest,
		TrajectorySizeBytes:  trajSize,
		AgentTraceJSON:       "{}",
		StartedAt:            ts,
		CreatedAt:            ts,
		UpdatedAt:            ts,
	}); err != nil {
		t.Fatalf("CreateAgentRun: %v", err)
	}

	if err := st.CreateVerificationBundle(ctx, &domain.VerificationBundle{
		ID:                    domain.MustNewID(),
		RepoID:                fx.repo.ID,
		StackID:               fx.stack.ID,
		ChangeID:              fx.change.ID,
		ChangeRevisionID:      fx.rev.ID,
		CommitSHA:             fx.rev.CommitSHA,
		TreeSHA:               fx.rev.TreeSHA,
		RunnerKind:            domain.RunnerDagger,
		Status:                domain.VerificationPassed,
		NetworkPolicy:         domain.NetworkPolicyNone,
		Command:               []string{"go", "test"},
		SASTSummaryJSON:       "{}",
		StdoutBlobSHA256:      &stdoutDigest,
		StdoutSizeBytes:       stdoutSize,
		StderrBlobSHA256:      &stderrDigest,
		StderrSizeBytes:       stderrSize,
		AttestationFormat:     domain.AttestationInTotoDSSEV1,
		AttestationBlobSHA256: &attestDigest,
		Artifacts: []domain.VerificationArtifact{
			{
				Kind:       "screenshot",
				BlobSHA256: artifactDigest,
				SizeBytes:  artifactSize,
				MimeType:   "image/png",
				URI:        "/api/v1/repositories/alice/core/blobs/" + artifactDigest,
			},
		},
		CreatedAt: ts,
		UpdatedAt: ts,
	}); err != nil {
		t.Fatalf("CreateVerificationBundle: %v", err)
	}

	if err := st.UpsertContextSnapshot(ctx, &domain.ContextSnapshot{
		ID:                 domain.MustNewID(),
		RepoID:             fx.repo.ID,
		BranchName:         "main",
		CommitSHA:          fx.rev.CommitSHA,
		TreeSHA:            fx.rev.TreeSHA,
		IndexKind:          domain.ContextIndexTreeSitterRepoMap,
		Status:             domain.ContextSnapshotReady,
		TokenBudget:        1500,
		SnapshotBlobSHA256: &snapDigest,
		SnapshotSizeBytes:  snapSize,
		CreatedAt:          ts,
	}); err != nil {
		t.Fatalf("UpsertContextSnapshot: %v", err)
	}

	refs, err := st.ReferencedBlobDigests(ctx)
	if err != nil {
		t.Fatalf("ReferencedBlobDigests: %v", err)
	}
	for _, d := range []string{trajDigest, stdoutDigest, stderrDigest, attestDigest, artifactDigest, snapDigest} {
		if _, ok := refs[d]; !ok {
			t.Fatalf("expected referenced digest %q missing from GC index", d)
		}
	}
	if _, ok := refs[orphanDigest]; ok {
		t.Fatalf("orphan digest %q should not appear in referenced index", orphanDigest)
	}

	// Within grace period -> 0 deleted.
	deleted, err := bs.GCUnreferencedBlobs(ctx, st, 1*time.Hour)
	if err != nil || deleted != 0 {
		t.Fatalf("GCUnreferencedBlobs(1h grace) = (%d, %v), want (0, nil)", deleted, err)
	}

	// Grace period = 0 -> deletes ONLY orphanDigest.
	deleted, err = bs.GCUnreferencedBlobs(ctx, st, 0)
	if err != nil || deleted != 1 {
		t.Fatalf("GCUnreferencedBlobs(0 grace) = (%d, %v), want (1, nil)", deleted, err)
	}
	if exists, _, _ := bs.StatBlob(ctx, orphanDigest); exists {
		t.Fatalf("expected orphan blob to be deleted")
	}
	for _, d := range []string{trajDigest, stdoutDigest, stderrDigest, attestDigest, artifactDigest, snapDigest} {
		if exists, _, _ := bs.StatBlob(ctx, d); !exists {
			t.Fatalf("expected referenced blob %q to survive GC", d)
		}
	}
}
