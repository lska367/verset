package hitl_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lska367/verset/internal/domain"
	"github.com/lska367/verset/internal/events"
	"github.com/lska367/verset/internal/hitl"
	"github.com/lska367/verset/internal/store/sqlite"
	"github.com/lska367/verset/internal/vcs/jjengine"
)

type stubStackRebaser struct {
	outcome   *hitl.StackRebaseOutcome
	err       error
	lastRepo  string
	lastTrunk string
	lastIDs   []string
}

func (r *stubStackRebaser) RebaseStackOntoTrunk(_ context.Context, repoPath, trunkBranch string, orderedChangeIDs []string) (*hitl.StackRebaseOutcome, error) {
	r.lastRepo = repoPath
	r.lastTrunk = trunkBranch
	r.lastIDs = slices.Clone(orderedChangeIDs)
	if r.err != nil {
		return nil, r.err
	}
	return r.outcome, nil
}

func TestStackCloseReopenAndBestOfN(t *testing.T) {
	h := newHITLHarness(t, nil)

	broker := events.NewBroker(32)
	defer broker.Close()
	evSvc := events.NewService(h.store, broker, nil, events.WithSyncDispatch(true))

	svc, err := hitl.NewService(hitl.Dependencies{
		Store:  h.store,
		Auth:   h.authSvc,
		Engine: h.engine,
		Events: evSvc,
	})
	if err != nil {
		t.Fatalf("hitl.NewService: %v", err)
	}

	repoCh, unsubRepo := broker.Subscribe("", h.repo.ID)
	defer unsubRepo()

	// Create an approved intent and two candidate stacks (Best-of-N).
	intent, err := svc.CreateIntent(h.ctx, hitl.CreateIntentRequest{
		RepoID:          h.repo.ID,
		Title:           "Best-of-N candidate evaluation",
		OriginKind:      domain.IntentOriginWebUI,
		CreatedByUserID: h.alice.ID,
		AssignedAgentID: &h.codeAgent.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, codeClaims := h.mintAgentToken(
		h.alice,
		h.codeAgent,
		&intent.ID,
		[]domain.Scope{domain.ScopeReadRepo, domain.ScopeWriteIntentPlan, domain.ScopeWriteChanges},
		[]string{"src/**"},
	)
	prop, err := svc.ProposePlan(h.ctx, hitl.ProposePlanRequest{
		IntentID:     intent.ID,
		PlanMarkdown: "Try two implementations",
		ActorClaims:  codeClaims,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.DecidePlan(h.ctx, hitl.PlanDecisionRequest{
		RepoID:      h.repo.ID,
		IntentID:    intent.ID,
		ActorUserID: h.alice.ID,
		Decision:    domain.PlanDecisionApprove,
		PlanVersion: prop.PlanVersion,
	}); err != nil {
		t.Fatal(err)
	}
	// Drain plan events from repoCh.
	drainEvents(repoCh, 2)

	patchA, err := h.engine.ApplyPatch(h.ctx, jjengine.ApplyPatchRequest{
		RepoID:          h.repo.ID,
		IntentID:        &intent.ID,
		Title:           "Candidate A",
		PatchMode:       "file_ops",
		FileOps:         []jjengine.FileOp{{Op: "upsert", Path: "src/app.go", Content: "package src\n\nfunc Value() int { return 10 }\n"}},
		Claims:          codeClaims,
		OperatorID:      h.alice.ID,
		AgentIdentityID: &h.codeAgent.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	patchB, err := h.engine.ApplyPatch(h.ctx, jjengine.ApplyPatchRequest{
		RepoID:          h.repo.ID,
		IntentID:        &intent.ID,
		Title:           "Candidate B",
		PatchMode:       "file_ops",
		FileOps:         []jjengine.FileOp{{Op: "upsert", Path: "src/app.go", Content: "package src\n\nfunc Value() int { return 20 }\n"}},
		Claims:          codeClaims,
		OperatorID:      h.alice.ID,
		AgentIdentityID: &h.codeAgent.ID,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. CloseStack transitions open -> closed, audits, and emits stack.closed.
	closedStack, err := svc.CloseStack(h.ctx, h.repo, patchA.StackID, h.bob.ID, "superseded by candidate B")
	if err != nil {
		t.Fatalf("CloseStack failed: %v", err)
	}
	if closedStack.Status != domain.StackClosed || closedStack.ClosedAt == nil {
		t.Fatalf("expected closed stack with closed_at, got %+v", closedStack)
	}
	if !h.hasAuditEvent("stack.closed", patchA.StackID) {
		t.Fatalf("expected stack.closed audit event")
	}
	expectEventType(t, repoCh, events.EventStackClosed)

	// Closing already closed stack fails with ErrInvalidTransition.
	if _, err := svc.CloseStack(h.ctx, h.repo, patchA.StackID, h.bob.ID, "double close"); !errors.Is(err, domain.ErrInvalidTransition) {
		t.Fatalf("expected ErrInvalidTransition on double close, got %v", err)
	}

	// 2. ReopenStack transitions closed -> open, clears closed_at, audits, and emits stack.reopened.
	reopenedStack, err := svc.ReopenStack(h.ctx, h.repo, patchA.StackID, h.bob.ID)
	if err != nil {
		t.Fatalf("ReopenStack failed: %v", err)
	}
	if reopenedStack.Status != domain.StackOpen || reopenedStack.ClosedAt != nil {
		t.Fatalf("expected reopened open stack with nil closed_at, got %+v", reopenedStack)
	}
	if !h.hasAuditEvent("stack.reopened", patchA.StackID) {
		t.Fatalf("expected stack.reopened audit event")
	}
	expectEventType(t, repoCh, events.EventStackReopened)

	// Reopening already open stack fails with ErrInvalidTransition.
	if _, err := svc.ReopenStack(h.ctx, h.repo, patchA.StackID, h.bob.ID); !errors.Is(err, domain.ErrInvalidTransition) {
		t.Fatalf("expected ErrInvalidTransition on double reopen, got %v", err)
	}

	// 3. SelectBestOfNStack atomically selects stack B with rank 1 and audits stack.best_of_n_selected.
	rank1 := 1
	selectedB, err := svc.SelectBestOfNStack(h.ctx, h.repo, intent.ID, patchB.StackID, &rank1, h.alice.ID)
	if err != nil {
		t.Fatalf("SelectBestOfNStack B failed: %v", err)
	}
	if !selectedB.IsSelected || selectedB.Rank == nil || *selectedB.Rank != 1 {
		t.Fatalf("expected stack B selected with rank 1, got %+v", selectedB)
	}
	if !h.hasAuditEvent("stack.best_of_n_selected", patchB.StackID) {
		t.Fatalf("expected stack.best_of_n_selected audit event")
	}
	expectEventType(t, repoCh, events.EventStackBestOfNSelected)

	// Switching selection to stack A clears is_selected on stack B.
	rank2 := 2
	selectedA, err := svc.SelectBestOfNStack(h.ctx, h.repo, intent.ID, patchA.StackID, &rank2, h.alice.ID)
	if err != nil {
		t.Fatalf("SelectBestOfNStack A failed: %v", err)
	}
	if !selectedA.IsSelected || selectedA.Rank == nil || *selectedA.Rank != 2 {
		t.Fatalf("expected stack A selected with rank 2, got %+v", selectedA)
	}
	reloadedB, err := h.store.GetStackByID(h.ctx, patchB.StackID)
	if err != nil || reloadedB.IsSelected {
		t.Fatalf("expected stack B is_selected=false after switching to A, got %+v err=%v", reloadedB, err)
	}

	// Invalid rank (<1) rejected.
	badRank := 0
	if _, err := svc.SelectBestOfNStack(h.ctx, h.repo, intent.ID, patchA.StackID, &badRank, h.alice.ID); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for rank=0, got %v", err)
	}
}

func TestRebaseStackPreservesUnchangedTreeApprovalsAndMarksOutdatedComments(t *testing.T) {
	h := newHITLHarness(t, nil)

	broker := events.NewBroker(32)
	defer broker.Close()
	evSvc := events.NewService(h.store, broker, nil, events.WithSyncDispatch(true))

	// Create 2 stacked changes on an approved intent.
	intent, err := h.hitlSvc.CreateIntent(h.ctx, hitl.CreateIntentRequest{
		RepoID:          h.repo.ID,
		Title:           "Stacked rebase test",
		OriginKind:      domain.IntentOriginWebUI,
		CreatedByUserID: h.alice.ID,
		AssignedAgentID: &h.codeAgent.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, codeClaims := h.mintAgentToken(
		h.alice,
		h.codeAgent,
		&intent.ID,
		[]domain.Scope{domain.ScopeReadRepo, domain.ScopeWriteIntentPlan, domain.ScopeWriteChanges},
		[]string{"src/**", "README.md"},
	)
	prop, err := h.hitlSvc.ProposePlan(h.ctx, hitl.ProposePlanRequest{
		IntentID:     intent.ID,
		PlanMarkdown: "Two stacked edits",
		ActorClaims:  codeClaims,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.hitlSvc.DecidePlan(h.ctx, hitl.PlanDecisionRequest{
		RepoID:      h.repo.ID,
		IntentID:    intent.ID,
		ActorUserID: h.alice.ID,
		Decision:    domain.PlanDecisionApprove,
		PlanVersion: prop.PlanVersion,
	}); err != nil {
		t.Fatal(err)
	}

	ch1Patch, err := h.engine.ApplyPatch(h.ctx, jjengine.ApplyPatchRequest{
		RepoID:          h.repo.ID,
		IntentID:        &intent.ID,
		Title:           "Change 1: src/app.go",
		PatchMode:       "file_ops",
		FileOps:         []jjengine.FileOp{{Op: "upsert", Path: "src/app.go", Content: "package src\n\nfunc Value() int { return 7 }\n"}},
		Claims:          codeClaims,
		OperatorID:      h.alice.ID,
		AgentIdentityID: &h.codeAgent.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	ch2Patch, err := h.engine.ApplyPatch(h.ctx, jjengine.ApplyPatchRequest{
		RepoID:           h.repo.ID,
		IntentID:         &intent.ID,
		StackID:          &ch1Patch.StackID,
		ParentJJChangeID: &ch1Patch.JJChangeID,
		Title:            "Change 2: README.md",
		PatchMode:        "file_ops",
		FileOps:          []jjengine.FileOp{{Op: "upsert", Path: "README.md", Content: "v2\n"}},
		Claims:           codeClaims,
		OperatorID:       h.alice.ID,
		AgentIdentityID:  &h.codeAgent.ID,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Verify and approve both changes, and attach open line comments to each.
	h.recordPassedVerification(ch1Patch, &intent.ID)
	h.recordPassedVerification(ch2Patch, &intent.ID)

	for _, p := range []*jjengine.ApplyPatchResult{ch1Patch, ch2Patch} {
		if _, err := h.hitlSvc.SubmitReview(h.ctx, hitl.ReviewSubmissionRequest{
			RepoID:           h.repo.ID,
			JJChangeID:       p.JJChangeID,
			ChangeRevisionID: p.RevisionID,
			ReviewerUserID:   h.bob.ID,
			Decision:         domain.ReviewDecisionApproved,
			Body:             "LGTM before rebase",
		}); err != nil {
			t.Fatalf("SubmitReview(%s): %v", p.JJChangeID, err)
		}
	}

	fp1 := "src/app.go"
	fp2 := "README.md"
	line1 := 1
	c1, err := h.hitlSvc.CreateComment(h.ctx, hitl.CreateCommentRequest{
		RepoID:           h.repo.ID,
		JJChangeID:       ch1Patch.JJChangeID,
		ChangeRevisionID: ch1Patch.RevisionID,
		AuthorUserID:     h.bob.ID,
		FilePath:         &fp1,
		LineStart:        &line1,
		BodyMarkdown:     "Nice helper",
		Severity:         domain.CommentSeverityInfo,
	})
	if err != nil {
		t.Fatal(err)
	}
	c2, err := h.hitlSvc.CreateComment(h.ctx, hitl.CreateCommentRequest{
		RepoID:           h.repo.ID,
		JJChangeID:       ch2Patch.JJChangeID,
		ChangeRevisionID: ch2Patch.RevisionID,
		AuthorUserID:     h.bob.ID,
		FilePath:         &fp2,
		LineStart:        &line1,
		BodyMarkdown:     "Update readme wording",
		Severity:         domain.CommentSeveritySuggestion,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Stub StackRebaser:
	// - ch1: new commit SHA, IDENTICAL tree SHA, clean -> approval MUST be preserved & c1 stays open!
	// - ch2: new commit SHA, NEW tree SHA, conflicted on README.md -> approval reset, conflict flagged, c2 marked outdated!
	rebaser := &stubStackRebaser{
		outcome: &hitl.StackRebaseOutcome{
			NewBaseCommitSHA: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			JJOpID:           "op-rebase-001",
			Changes: []hitl.RebasedChangeResult{
				{
					JJChangeID:   ch1Patch.JJChangeID,
					NewCommitSHA: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
					NewTreeSHA:   ch1Patch.TreeSHA, // unchanged tree!
					ParentSHAs:   []string{"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
					HasConflicts: false,
				},
				{
					JJChangeID:    ch2Patch.JJChangeID,
					NewCommitSHA:  "cccccccccccccccccccccccccccccccccccccccc",
					NewTreeSHA:    "dddddddddddddddddddddddddddddddddddddddd", // changed tree!
					ParentSHAs:    []string{"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"},
					HasConflicts:  true,
					ConflictFiles: []string{"README.md"},
					ChangedFiles:  []string{"README.md"},
				},
			},
		},
	}

	svc, err := hitl.NewService(hitl.Dependencies{
		Store:        h.store,
		Auth:         h.authSvc,
		Engine:       h.engine,
		Events:       evSvc,
		StackRebaser: rebaser,
	})
	if err != nil {
		t.Fatal(err)
	}

	repoCh, unsub := broker.Subscribe("", h.repo.ID)
	defer unsub()

	res, err := svc.RebaseStack(h.ctx, h.repo, ch1Patch.StackID, h.alice.ID)
	if err != nil {
		t.Fatalf("RebaseStack failed: %v", err)
	}
	if !res.HasConflicts || res.OutdatedCommentsTotal != 1 || res.NewBaseCommitSHA != "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" {
		t.Fatalf("unexpected RebaseStackResult: %+v", res)
	}
	if len(rebaser.lastIDs) != 2 || rebaser.lastIDs[0] != ch1Patch.JJChangeID || rebaser.lastIDs[1] != ch2Patch.JJChangeID {
		t.Fatalf("unexpected orderedChangeIDs passed to StackRebaser: %v", rebaser.lastIDs)
	}

	// Verify ch1 kept ReviewApproved and created revision #2 with server_rebase source.
	reloadedCh1, err := h.store.GetChangeByID(h.ctx, ch1Patch.ChangeID)
	if err != nil {
		t.Fatal(err)
	}
	if reloadedCh1.ReviewState != domain.ReviewApproved {
		t.Fatalf("expected ch1 approval preserved on identical tree_sha, got %s", reloadedCh1.ReviewState)
	}
	if reloadedCh1.CurrentRevisionNo != 2 || reloadedCh1.CurrentCommitSHA != "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb" {
		t.Fatalf("expected ch1 revision #2 with new commit SHA, got rev=%d sha=%s", reloadedCh1.CurrentRevisionNo, reloadedCh1.CurrentCommitSHA)
	}
	if reloadedCh1.ConflictState != domain.ConflictClean {
		t.Fatalf("expected ch1 clean, got %s", reloadedCh1.ConflictState)
	}
	c1After, err := h.store.GetReviewCommentByID(h.ctx, c1.ID)
	if err != nil || c1After.Status != domain.CommentStatusOpen {
		t.Fatalf("expected c1 on unchanged tree to remain open, got %+v err=%v", c1After, err)
	}

	// Verify ch2 reset ReviewPending, marked conflicted, and c2 marked outdated.
	reloadedCh2, err := h.store.GetChangeByID(h.ctx, ch2Patch.ChangeID)
	if err != nil {
		t.Fatal(err)
	}
	if reloadedCh2.ReviewState != domain.ReviewPending {
		t.Fatalf("expected ch2 review reset to pending on changed/conflicted tree, got %s", reloadedCh2.ReviewState)
	}
	if reloadedCh2.ConflictState != domain.ConflictConflicted || !slices.Equal(reloadedCh2.ConflictPaths, []string{"README.md"}) {
		t.Fatalf("expected ch2 conflicted on README.md, got state=%s paths=%v", reloadedCh2.ConflictState, reloadedCh2.ConflictPaths)
	}
	c2After, err := h.store.GetReviewCommentByID(h.ctx, c2.ID)
	if err != nil || c2After.Status != domain.CommentStatusOutdated {
		t.Fatalf("expected c2 on modified README.md to be outdated, got %+v err=%v", c2After, err)
	}

	// Verify audit event and SSE event.
	if !h.hasAuditEvent("stack.rebased", ch1Patch.StackID) {
		t.Fatalf("expected stack.rebased audit event")
	}
	expectEventType(t, repoCh, events.EventStackRebased)
}

func TestSuggestedChangeApplyAndOutdatedComments(t *testing.T) {
	h := newHITLHarness(t, nil)

	broker := events.NewBroker(32)
	defer broker.Close()
	evSvc := events.NewService(h.store, broker, nil, events.WithSyncDispatch(true))

	svc, err := hitl.NewService(hitl.Dependencies{
		Store:  h.store,
		Auth:   h.authSvc,
		Engine: h.engine, // automatically wired as default PatchApplier!
		Events: evSvc,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Create an approved intent and change editing src/app.go.
	intent, err := svc.CreateIntent(h.ctx, hitl.CreateIntentRequest{
		RepoID:          h.repo.ID,
		Title:           "Suggested patch workflow",
		OriginKind:      domain.IntentOriginWebUI,
		CreatedByUserID: h.alice.ID,
		AssignedAgentID: &h.codeAgent.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, codeClaims := h.mintAgentToken(
		h.alice,
		h.codeAgent,
		&intent.ID,
		[]domain.Scope{domain.ScopeReadRepo, domain.ScopeWriteIntentPlan, domain.ScopeWriteChanges},
		[]string{"src/**"},
	)
	prop, err := svc.ProposePlan(h.ctx, hitl.ProposePlanRequest{
		IntentID:     intent.ID,
		PlanMarkdown: "Edit src/app.go",
		ActorClaims:  codeClaims,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.DecidePlan(h.ctx, hitl.PlanDecisionRequest{
		RepoID:      h.repo.ID,
		IntentID:    intent.ID,
		ActorUserID: h.alice.ID,
		Decision:    domain.PlanDecisionApprove,
		PlanVersion: prop.PlanVersion,
	}); err != nil {
		t.Fatal(err)
	}

	patchRes, err := h.engine.ApplyPatch(h.ctx, jjengine.ApplyPatchRequest{
		RepoID:          h.repo.ID,
		IntentID:        &intent.ID,
		Title:           "feat: return 2",
		PatchMode:       "file_ops",
		FileOps:         []jjengine.FileOp{{Op: "upsert", Path: "src/app.go", Content: "package src\n\nfunc Value() int { return 2 }\n"}},
		Claims:          codeClaims,
		OperatorID:      h.alice.ID,
		AgentIdentityID: &h.codeAgent.ID,
	})
	if err != nil {
		t.Fatal(err)
	}

	fpApp := "src/app.go"
	fpReadme := "README.md"
	line3 := 3
	line1 := 1

	// Invalid suggested patches rejected.
	if _, err := svc.CreateComment(h.ctx, hitl.CreateCommentRequest{
		RepoID:           h.repo.ID,
		JJChangeID:       patchRes.JJChangeID,
		ChangeRevisionID: patchRes.RevisionID,
		AuthorUserID:     h.bob.ID,
		FilePath:         &fpApp,
		BodyMarkdown:     "Bad patch",
		SuggestedPatch:   "just plain text without diff headers",
	}); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for malformed suggested_patch, got %v", err)
	}
	if _, err := svc.CreateComment(h.ctx, hitl.CreateCommentRequest{
		RepoID:           h.repo.ID,
		JJChangeID:       patchRes.JJChangeID,
		ChangeRevisionID: patchRes.RevisionID,
		AuthorUserID:     h.bob.ID,
		BodyMarkdown:     "Whitespace patch",
		SuggestedPatch:   "   \n\t ",
	}); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for whitespace suggested_patch, got %v", err)
	}

	// Valid suggested patch on src/app.go changing 2 -> 99.
	validDiff := strings.Join([]string{
		"--- a/src/app.go",
		"+++ b/src/app.go",
		"@@ -1,3 +1,3 @@",
		" package src",
		" ",
		"-func Value() int { return 2 }",
		"+func Value() int { return 99 }",
		"",
	}, "\n")

	suggComment, err := svc.AddComment(h.ctx, hitl.CreateCommentRequest{
		RepoID:           h.repo.ID,
		JJChangeID:       patchRes.JJChangeID,
		ChangeRevisionID: patchRes.RevisionID,
		AuthorUserID:     h.bob.ID,
		FilePath:         &fpApp,
		LineStart:        &line3,
		BodyMarkdown:     "Please return 99 instead",
		Severity:         domain.CommentSeveritySuggestion,
		SuggestedPatch:   validDiff,
	})
	if err != nil {
		t.Fatalf("AddComment with suggested patch: %v", err)
	}
	if suggComment.SuggestedPatch != validDiff {
		t.Fatalf("expected suggested_patch persisted")
	}

	// Sibling open comment on same file (src/app.go) -> should become outdated when suggestion is applied.
	otherAppComment, err := svc.CreateComment(h.ctx, hitl.CreateCommentRequest{
		RepoID:           h.repo.ID,
		JJChangeID:       patchRes.JJChangeID,
		ChangeRevisionID: patchRes.RevisionID,
		AuthorUserID:     h.bob.ID,
		FilePath:         &fpApp,
		LineStart:        &line3,
		BodyMarkdown:     "Another note on app.go",
		Severity:         domain.CommentSeverityInfo,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Unrelated open comment on README.md -> should remain open.
	readmeComment, err := svc.CreateComment(h.ctx, hitl.CreateCommentRequest{
		RepoID:           h.repo.ID,
		JJChangeID:       patchRes.JJChangeID,
		ChangeRevisionID: patchRes.RevisionID,
		AuthorUserID:     h.bob.ID,
		FilePath:         &fpReadme,
		LineStart:        &line1,
		BodyMarkdown:     "Note on README",
		Severity:         domain.CommentSeverityInfo,
	})
	if err != nil {
		t.Fatal(err)
	}

	repoCh, unsub := broker.Subscribe("", h.repo.ID)
	defer unsub()

	// ApplySuggestedChange executes real jjengine.ApplyPatch end-to-end!
	newRev, err := svc.ApplySuggestedChange(h.ctx, h.repo, suggComment.ID, h.alice.ID)
	if err != nil {
		t.Fatalf("ApplySuggestedChange failed: %v", err)
	}
	if newRev.RevisionNo != 2 || newRev.ID == patchRes.RevisionID || newRev.TreeSHA == patchRes.TreeSHA {
		t.Fatalf("expected new revision #2 with new tree SHA, got %+v", newRev)
	}

	// Verify suggestion comment is resolved and linked to newRev.ID.
	reloadedSugg, err := h.store.GetReviewCommentByID(h.ctx, suggComment.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reloadedSugg.Status != domain.CommentStatusResolved || reloadedSugg.SuggestionAppliedRevID != newRev.ID {
		t.Fatalf("expected applied suggestion resolved with rev %s, got status=%s applied=%s",
			newRev.ID, reloadedSugg.Status, reloadedSugg.SuggestionAppliedRevID)
	}

	// Verify sibling comment on src/app.go is outdated while README.md comment stays open.
	reloadedOther, err := h.store.GetReviewCommentByID(h.ctx, otherAppComment.ID)
	if err != nil || reloadedOther.Status != domain.CommentStatusOutdated {
		t.Fatalf("expected other src/app.go comment outdated, got %+v err=%v", reloadedOther, err)
	}
	reloadedReadme, err := h.store.GetReviewCommentByID(h.ctx, readmeComment.ID)
	if err != nil || reloadedReadme.Status != domain.CommentStatusOpen {
		t.Fatalf("expected untouched README.md comment to remain open, got %+v err=%v", reloadedReadme, err)
	}

	if !h.hasAuditEvent("hitl.suggestion_applied", suggComment.ID) {
		t.Fatalf("expected hitl.suggestion_applied audit event")
	}
	expectEventType(t, repoCh, events.EventCommentSuggestionApplied)

	// Re-applying already applied comment fails with ErrConflict.
	if _, err := svc.ApplySuggestedChange(h.ctx, h.repo, suggComment.ID, h.alice.ID); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("expected ErrConflict re-applying suggestion, got %v", err)
	}
	// Applying comment without suggested_patch fails with ErrInvalidInput.
	if _, err := svc.ApplySuggestedChange(h.ctx, h.repo, readmeComment.ID, h.alice.ID); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput applying comment without patch, got %v", err)
	}

	// Exported MarkOutdatedCommentsForChange marks README.md comment outdated.
	marked, err := svc.MarkOutdatedCommentsForChange(h.ctx, patchRes.ChangeID, []string{"README.md"})
	if err != nil || marked != 1 {
		t.Fatalf("MarkOutdatedCommentsForChange = (%d, %v), want (1, nil)", marked, err)
	}
	reloadedReadme, err = h.store.GetReviewCommentByID(h.ctx, readmeComment.ID)
	if err != nil || reloadedReadme.Status != domain.CommentStatusOutdated {
		t.Fatalf("expected README.md comment outdated after MarkOutdatedCommentsForChange, got %+v err=%v", reloadedReadme, err)
	}
}

func TestMergeGateAttestationEnforcement(t *testing.T) {
	policy := domain.RepoPolicy{
		AllowOperatorApproveAgent: true,
		RequirePlanGate:           false,
		RequireVerification:       true,
		RequireAttestationOnMerge: true,
	}
	h := newHITLHarness(t, &policy)

	blobs, err := sqlite.NewBlobStore(h.cfg.DataDir)
	if err != nil {
		t.Fatalf("NewBlobStore: %v", err)
	}

	// Create a change and approve it.
	patchRes, err := h.engine.ApplyPatch(h.ctx, jjengine.ApplyPatchRequest{
		RepoID:          h.repo.ID,
		Title:           "feat: attested change",
		PatchMode:       "file_ops",
		FileOps:         []jjengine.FileOp{{Op: "upsert", Path: "src/app.go", Content: "package src\n\nfunc Value() int { return 55 }\n"}},
		OperatorID:      h.alice.ID,
		AgentIdentityID: &h.codeAgent.ID,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Record an UNATTESTED passed verification first.
	h.recordPassedVerification(patchRes, nil)

	if _, err := h.hitlSvc.SubmitReview(h.ctx, hitl.ReviewSubmissionRequest{
		RepoID:           h.repo.ID,
		JJChangeID:       patchRes.JJChangeID,
		ChangeRevisionID: patchRes.RevisionID,
		ReviewerUserID:   h.bob.ID,
		Decision:         domain.ReviewDecisionApproved,
		Body:             "Approved",
	}); err != nil {
		t.Fatal(err)
	}

	// 1. Fail-closed when RequireAttestationOnMerge is true and verifier/blobs are missing.
	if _, err := h.hitlSvc.MergeStack(h.ctx, hitl.MergeStackRequest{
		RepoID:         h.repo.ID,
		StackID:        patchRes.StackID,
		MergedByUserID: h.alice.ID,
	}); !errors.Is(err, domain.ErrAttestationInvalid) {
		t.Fatalf("expected ErrAttestationInvalid when verifier/blobs not wired, got %v", err)
	}

	// Wire Blobs + AttestationVerifier.
	var verifiedPayload []byte
	allowSig := false
	svc, err := hitl.NewService(hitl.Dependencies{
		Store:  h.store,
		Auth:   h.authSvc,
		Engine: h.engine,
		Blobs:  blobs,
		AttestationVerifier: hitl.AttestationVerifierFunc(func(envelope []byte) error {
			verifiedPayload = append([]byte(nil), envelope...)
			if !allowSig {
				return errors.New("bad ed25519 signature")
			}
			return nil
		}),
	})
	if err != nil {
		t.Fatal(err)
	}

	// 2. Latest passed verification has AttestationNone -> ErrAttestationInvalid.
	if _, err := svc.MergeStack(h.ctx, hitl.MergeStackRequest{
		RepoID:         h.repo.ID,
		StackID:        patchRes.StackID,
		MergedByUserID: h.alice.ID,
	}); !errors.Is(err, domain.ErrAttestationInvalid) {
		t.Fatalf("expected ErrAttestationInvalid for unattested bundle, got %v", err)
	}

	// 3. Store DSSE envelope blob & record attested passed bundle; tampered signature -> ErrAttestationInvalid.
	envelopeBytes := []byte(`{"payloadType":"application/vnd.in-toto+json","payload":"e30=","signatures":[{"keyid":"k1","sig":"abc"}]}`)
	blobSHA, _, err := blobs.PutBlob(h.ctx, bytes.NewReader(envelopeBytes))
	if err != nil {
		t.Fatal(err)
	}
	now := domain.NowUTC()
	if err := h.store.CreateVerificationBundle(h.ctx, &domain.VerificationBundle{
		ID:                    domain.MustNewID(),
		RepoID:                h.repo.ID,
		StackID:               patchRes.StackID,
		ChangeID:              patchRes.ChangeID,
		ChangeRevisionID:      patchRes.RevisionID,
		CommitSHA:             patchRes.CommitSHA,
		TreeSHA:               patchRes.TreeSHA,
		RunnerKind:            domain.RunnerRootlessContainer,
		Status:                domain.VerificationPassed,
		EnvironmentDigest:     "oci://local-test",
		NetworkPolicy:         domain.NetworkPolicyNone,
		Command:               []string{"go", "test", "./..."},
		FlakyTests:            []string{},
		SASTSummaryJSON:       "{}",
		Artifacts:             []domain.VerificationArtifact{},
		AttestationFormat:     domain.AttestationInTotoDSSEV1,
		AttestationBlobSHA256: &blobSHA,
		CreatedAt:             now,
		UpdatedAt:             now,
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := svc.MergeStack(h.ctx, hitl.MergeStackRequest{
		RepoID:         h.repo.ID,
		StackID:        patchRes.StackID,
		MergedByUserID: h.alice.ID,
	}); !errors.Is(err, domain.ErrAttestationInvalid) {
		t.Fatalf("expected ErrAttestationInvalid on failed DSSE signature check, got %v", err)
	}
	if !bytes.Equal(verifiedPayload, envelopeBytes) {
		t.Fatalf("expected verifier to receive exact DSSE blob bytes")
	}

	// 4. Valid DSSE signature -> MergeStack succeeds!
	allowSig = true
	mergeRes, err := svc.MergeStack(h.ctx, hitl.MergeStackRequest{
		RepoID:         h.repo.ID,
		StackID:        patchRes.StackID,
		MergedByUserID: h.alice.ID,
	})
	if err != nil {
		t.Fatalf("MergeStack with valid DSSE attestation failed: %v", err)
	}
	if mergeRes.MergeCommitSHA == "" {
		t.Fatalf("expected merge commit SHA")
	}
}

func TestMergeGateCodeOwnersEnforcement(t *testing.T) {
	policy := domain.RepoPolicy{
		AllowOperatorApproveAgent: true,
		RequirePlanGate:           false,
		RequireVerification:       true,
		RequireCodeOwners:         true,
	}
	h := newHITLHarness(t, &policy)

	// Set up an organization and team (@acme/security) with bob as member to verify team matching too.
	now := domain.NowUTC()
	org := &domain.Organization{
		OrgID:           domain.MustNewID(),
		Slug:            "acme",
		DisplayName:     "Acme Corp",
		PolicyJSON:      "{}",
		CreatedByUserID: h.alice.ID,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if err := h.store.CreateOrganization(h.ctx, org); err != nil {
		t.Fatal(err)
	}
	team := &domain.Team{
		TeamID:    domain.MustNewID(),
		OrgID:     org.OrgID,
		Slug:      "security",
		Name:      "Security Team",
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := h.store.CreateTeam(h.ctx, team); err != nil {
		t.Fatal(err)
	}
	if err := h.store.UpsertTeamMember(h.ctx, &domain.TeamMember{
		TeamID:    team.TeamID,
		UserID:    h.bob.ID,
		Role:      domain.TeamRoleMember,
		CreatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}

	requiredOwners := []string{"@bob"}
	var matchedPaths []string
	svc, err := hitl.NewService(hitl.Dependencies{
		Store:  h.store,
		Auth:   h.authSvc,
		Engine: h.engine,
		CodeOwners: hitl.CodeOwnersMatcherFunc(func(_ context.Context, _, _ string, paths []string) ([]string, error) {
			matchedPaths = slices.Clone(paths)
			return requiredOwners, nil
		}),
	})
	if err != nil {
		t.Fatal(err)
	}

	// Agent edits src/app.go; verified; Alice (operator) approves (NOT @bob).
	patchRes, err := h.engine.ApplyPatch(h.ctx, jjengine.ApplyPatchRequest{
		RepoID:          h.repo.ID,
		Title:           "feat: codeowner protected change",
		PatchMode:       "file_ops",
		FileOps:         []jjengine.FileOp{{Op: "upsert", Path: "src/app.go", Content: "package src\n\nfunc Value() int { return 88 }\n"}},
		OperatorID:      h.alice.ID,
		AgentIdentityID: &h.codeAgent.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	h.recordPassedVerification(patchRes, nil)

	if _, err := svc.SubmitReview(h.ctx, hitl.ReviewSubmissionRequest{
		RepoID:           h.repo.ID,
		JJChangeID:       patchRes.JJChangeID,
		ChangeRevisionID: patchRes.RevisionID,
		ReviewerUserID:   h.alice.ID,
		Decision:         domain.ReviewDecisionApproved,
		Body:             "Alice approves",
	}); err != nil {
		t.Fatal(err)
	}

	// 1. Missing @bob approval -> ErrCodeOwnerRequired!
	if _, err := svc.MergeStack(h.ctx, hitl.MergeStackRequest{
		RepoID:         h.repo.ID,
		StackID:        patchRes.StackID,
		MergedByUserID: h.alice.ID,
	}); !errors.Is(err, domain.ErrCodeOwnerRequired) {
		t.Fatalf("expected ErrCodeOwnerRequired when only non-owner approved, got %v", err)
	}
	if !slices.Contains(matchedPaths, "src/app.go") {
		t.Fatalf("expected CodeOwnersMatcher to receive src/app.go, got %v", matchedPaths)
	}
	if !h.hasAuditEvent("hitl.merge_codeowner_missing", patchRes.StackID) {
		t.Fatalf("expected hitl.merge_codeowner_missing audit event")
	}

	// 2. Test team owner (@acme/security) also denies Alice alone, then succeeds once Bob approves!
	requiredOwners = []string{"@acme/security"}
	if _, err := svc.MergeStack(h.ctx, hitl.MergeStackRequest{
		RepoID:         h.repo.ID,
		StackID:        patchRes.StackID,
		MergedByUserID: h.alice.ID,
	}); !errors.Is(err, domain.ErrCodeOwnerRequired) {
		t.Fatalf("expected ErrCodeOwnerRequired for @acme/security with only Alice approval, got %v", err)
	}

	// Bob approves -> satisfies @acme/security (and @bob)!
	if _, err := svc.SubmitReview(h.ctx, hitl.ReviewSubmissionRequest{
		RepoID:           h.repo.ID,
		JJChangeID:       patchRes.JJChangeID,
		ChangeRevisionID: patchRes.RevisionID,
		ReviewerUserID:   h.bob.ID,
		Decision:         domain.ReviewDecisionApproved,
		Body:             "Code owner LGTM",
	}); err != nil {
		t.Fatal(err)
	}

	mergeRes, err := svc.MergeStack(h.ctx, hitl.MergeStackRequest{
		RepoID:         h.repo.ID,
		StackID:        patchRes.StackID,
		MergedByUserID: h.alice.ID,
	})
	if err != nil {
		t.Fatalf("MergeStack after CODEOWNER approval failed: %v", err)
	}
	if mergeRes.MergeCommitSHA == "" {
		t.Fatalf("expected merge commit SHA")
	}
}

func TestHITLEventEmissionsAcrossExistingFlows(t *testing.T) {
	h := newHITLHarness(t, nil)

	// Wire real *events.Service with Broker + Sync Dispatcher + httptest webhook receiver!
	var (
		mu             sync.Mutex
		webhookEvents  []string
		webhookSigPass = true
	)
	secret := "hitl_webhook_secret"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		evType := r.Header.Get("X-Verset-Event")
		unixTS := r.Header.Get("X-Verset-Timestamp-Unix")
		sig := r.Header.Get("X-Verset-Signature-256")
		mu.Lock()
		webhookEvents = append(webhookEvents, evType)
		if !events.VerifyWebhookSignature(secret, unixTS, body, sig) {
			webhookSigPass = false
		}
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	now := domain.NowUTC()
	if err := h.store.CreateOutboundWebhook(h.ctx, &domain.OutboundWebhook{
		WebhookID:       domain.MustNewID(),
		RepoID:          h.repo.ID,
		URL:             srv.URL,
		Secret:          secret,
		Events:          []string{"*"},
		IsActive:        true,
		CreatedByUserID: h.alice.ID,
		CreatedAt:       now,
		UpdatedAt:       now,
	}); err != nil {
		t.Fatal(err)
	}

	broker := events.NewBroker(64)
	defer broker.Close()
	dispatcher := events.NewDispatcher(h.store, events.WithAllowPrivateTargetsForTest(true))
	evSvc := events.NewService(h.store, broker, dispatcher, events.WithSyncDispatch(true))

	svc, err := hitl.NewService(hitl.Dependencies{
		Store:  h.store,
		Auth:   h.authSvc,
		Engine: h.engine,
		Events: evSvc,
	})
	if err != nil {
		t.Fatal(err)
	}

	repoCh, unsubRepo := broker.Subscribe("", h.repo.ID)
	defer unsubRepo()

	// Run full lifecycle: ProposePlan -> DecidePlan(revise) -> ProposePlan -> DecidePlan(approve)
	// -> ApplyPatch -> CreateComment -> SubmitReview -> MergeStack.
	intent, err := svc.CreateIntent(h.ctx, hitl.CreateIntentRequest{
		RepoID:          h.repo.ID,
		Title:           "Full HITL event flow",
		OriginKind:      domain.IntentOriginWebUI,
		CreatedByUserID: h.alice.ID,
		AssignedAgentID: &h.codeAgent.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, codeClaims := h.mintAgentToken(
		h.alice,
		h.codeAgent,
		&intent.ID,
		[]domain.Scope{domain.ScopeReadRepo, domain.ScopeWriteIntentPlan, domain.ScopeWriteChanges},
		[]string{"src/**"},
	)

	p1, err := svc.ProposePlan(h.ctx, hitl.ProposePlanRequest{
		IntentID:     intent.ID,
		PlanMarkdown: "Draft plan v1",
		ActorClaims:  codeClaims,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.DecidePlan(h.ctx, hitl.PlanDecisionRequest{
		RepoID:      h.repo.ID,
		IntentID:    intent.ID,
		ActorUserID: h.alice.ID,
		Decision:    domain.PlanDecisionRequestRevision,
		PlanVersion: p1.PlanVersion,
		Comment:     "Add details",
	}); err != nil {
		t.Fatal(err)
	}
	p2, err := svc.ProposePlan(h.ctx, hitl.ProposePlanRequest{
		IntentID:     intent.ID,
		PlanMarkdown: "Detailed plan v2",
		ActorClaims:  codeClaims,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.DecidePlan(h.ctx, hitl.PlanDecisionRequest{
		RepoID:      h.repo.ID,
		IntentID:    intent.ID,
		ActorUserID: h.alice.ID,
		Decision:    domain.PlanDecisionApprove,
		PlanVersion: p2.PlanVersion,
	}); err != nil {
		t.Fatal(err)
	}

	patchRes, err := h.engine.ApplyPatch(h.ctx, jjengine.ApplyPatchRequest{
		RepoID:          h.repo.ID,
		IntentID:        &intent.ID,
		Title:           "feat: emit events",
		PatchMode:       "file_ops",
		FileOps:         []jjengine.FileOp{{Op: "upsert", Path: "src/app.go", Content: "package src\n\nfunc Value() int { return 123 }\n"}},
		Claims:          codeClaims,
		OperatorID:      h.alice.ID,
		AgentIdentityID: &h.codeAgent.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	h.recordPassedVerification(patchRes, &intent.ID)

	if _, err := svc.CreateComment(h.ctx, hitl.CreateCommentRequest{
		RepoID:           h.repo.ID,
		JJChangeID:       patchRes.JJChangeID,
		ChangeRevisionID: patchRes.RevisionID,
		AuthorUserID:     h.bob.ID,
		BodyMarkdown:     "Looks clean!",
		Severity:         domain.CommentSeverityInfo,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SubmitReview(h.ctx, hitl.ReviewSubmissionRequest{
		RepoID:           h.repo.ID,
		JJChangeID:       patchRes.JJChangeID,
		ChangeRevisionID: patchRes.RevisionID,
		ReviewerUserID:   h.bob.ID,
		Decision:         domain.ReviewDecisionApproved,
		Body:             "LGTM",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.MergeStack(h.ctx, hitl.MergeStackRequest{
		RepoID:         h.repo.ID,
		StackID:        patchRes.StackID,
		MergedByUserID: h.bob.ID,
	}); err != nil {
		t.Fatal(err)
	}

	wantSequence := []string{
		events.EventIntentPlanPending,
		events.EventIntentPlanRevised,
		events.EventIntentPlanPending,
		events.EventIntentPlanApproved,
		events.EventCommentCreated,
		events.EventReviewSubmitted,
		events.EventStackMerged,
	}

	for _, want := range wantSequence {
		expectEventType(t, repoCh, want)
	}

	mu.Lock()
	gotWebhooks := slices.Clone(webhookEvents)
	sigOK := webhookSigPass
	mu.Unlock()

	if !sigOK {
		t.Fatalf("at least one outbound webhook had an invalid HMAC-SHA256 signature")
	}
	if !slices.Equal(gotWebhooks, wantSequence) {
		t.Fatalf("webhook event sequence = %v, want %v", gotWebhooks, wantSequence)
	}

	// Verify Alice (operator/creator) received inbox notifications for agent plan proposals, Bob's comment/review, and Bob's merge.
	aliceUnread, err := h.store.CountUnreadNotifications(h.ctx, h.alice.ID)
	if err != nil {
		t.Fatal(err)
	}
	if aliceUnread < 5 {
		t.Fatalf("expected >= 5 unread notifications for alice, got %d", aliceUnread)
	}
}

func expectEventType(t *testing.T, ch <-chan events.Event, want string) events.Event {
	t.Helper()
	select {
	case ev := <-ch:
		if ev.Type != want {
			t.Fatalf("received SSE event type %q, want %q (payload=%+v)", ev.Type, want, ev.Payload)
		}
		return ev
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for SSE event %q", want)
		return events.Event{}
	}
}

func drainEvents(ch <-chan events.Event, count int) {
	for i := 0; i < count; i++ {
		select {
		case <-ch:
		case <-time.After(time.Second):
			return
		}
	}
}
