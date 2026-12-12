package sqlite_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	_ "modernc.org/sqlite"

	"github.com/verset-dev/verset/internal/domain"
)

func TestAuthorApproverIsolationMatrix(t *testing.T) {
	ctx := context.Background()
	st, _ := openTestStore(t)
	fx := seedFixtures(t, st)
	ts := domain.NowUTC()

	// Create a second human-authored Change (agent_identity_id == nil) by Alice.
	humanChange := &domain.Change{
		ID:                       domain.MustNewID(),
		RepoID:                   fx.repo.ID,
		StackID:                  fx.stack.ID,
		JJChangeID:               "mmmmmmmmmmmmmmmmmmmmmmmmmmmmmmmm",
		ParentChangeID:           &fx.change.ID,
		Position:                 2,
		Title:                    "Human authored change",
		CurrentRevisionNo:        1,
		CurrentCommitSHA:         "2222222222222222222222222222222222222222",
		CurrentTreeSHA:           "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		ConflictState:            domain.ConflictClean,
		ConflictPaths:            []string{},
		ReviewState:              domain.ReviewPending,
		LatestVerificationStatus: domain.VerificationPending,
		OperatorID:               fx.userAlice.ID,
		AgentIdentityID:          nil,
		CreatedAt:                ts,
		UpdatedAt:                ts,
	}
	if err := st.CreateChange(ctx, humanChange); err != nil {
		t.Fatalf("CreateChange(humanChange): %v", err)
	}

	// Create a tainted-origin Change authored by Agent under Alice.
	taintedChange := &domain.Change{
		ID:                       domain.MustNewID(),
		RepoID:                   fx.repo.ID,
		StackID:                  fx.stack.ID,
		JJChangeID:               "nnnnnnnnnnnnnnnnnnnnnnnnnnnnnnnn",
		ParentChangeID:           &humanChange.ID,
		Position:                 3,
		Title:                    "Tainted agent change",
		CurrentRevisionNo:        1,
		CurrentCommitSHA:         "3333333333333333333333333333333333333333",
		CurrentTreeSHA:           "cccccccccccccccccccccccccccccccccccccccc",
		ConflictState:            domain.ConflictClean,
		ConflictPaths:            []string{},
		ReviewState:              domain.ReviewPending,
		LatestVerificationStatus: domain.VerificationPending,
		OperatorID:               fx.userAlice.ID,
		AgentIdentityID:          &fx.agentCode.ID,
		TaintedOrigin:            true,
		CreatedAt:                ts,
		UpdatedAt:                ts,
	}
	if err := st.CreateChange(ctx, taintedChange); err != nil {
		t.Fatalf("CreateChange(taintedChange): %v", err)
	}

	cases := []struct {
		name   string
		params domain.ReviewEligibilityParams
		want   domain.ReviewEligibilityVerdict
	}{
		{
			name: "agent_cannot_approve",
			params: domain.ReviewEligibilityParams{
				ChangeID:                  fx.change.ID,
				ReviewerUserID:            fx.userAlice.ID,
				ReviewerAgentID:           &fx.agentRev.ID,
				Decision:                  domain.ReviewDecisionApproved,
				AllowOperatorApproveAgent: true,
			},
			want: domain.ReviewEligibilityDenyAgentApprovalForbidden,
		},
		{
			name: "same_agent_cannot_self_review",
			params: domain.ReviewEligibilityParams{
				ChangeID:                  fx.change.ID,
				ReviewerUserID:            fx.userAlice.ID,
				ReviewerAgentID:           &fx.agentCode.ID,
				Decision:                  domain.ReviewDecisionCommented,
				AllowOperatorApproveAgent: true,
			},
			want: domain.ReviewEligibilityDenySameAgentSelfReview,
		},
		{
			name: "independent_review_bot_can_request_changes",
			params: domain.ReviewEligibilityParams{
				ChangeID:                  fx.change.ID,
				ReviewerUserID:            fx.userAlice.ID,
				ReviewerAgentID:           &fx.agentRev.ID,
				Decision:                  domain.ReviewDecisionChangesRequested,
				AllowOperatorApproveAgent: true,
			},
			want: domain.ReviewEligibilityAllow,
		},
		{
			name: "human_author_cannot_self_approve_by_default",
			params: domain.ReviewEligibilityParams{
				ChangeID:                  humanChange.ID,
				ReviewerUserID:            fx.userAlice.ID,
				ReviewerAgentID:           nil,
				Decision:                  domain.ReviewDecisionApproved,
				AllowOperatorApproveAgent: true,
				AllowHumanSelfApprove:     false,
			},
			want: domain.ReviewEligibilityDenyHumanSelfApproval,
		},
		{
			name: "human_author_allowed_when_solo_override_enabled",
			params: domain.ReviewEligibilityParams{
				ChangeID:                  humanChange.ID,
				ReviewerUserID:            fx.userAlice.ID,
				ReviewerAgentID:           nil,
				Decision:                  domain.ReviewDecisionApproved,
				AllowOperatorApproveAgent: true,
				AllowHumanSelfApprove:     true,
			},
			want: domain.ReviewEligibilityAllow,
		},
		{
			name: "second_human_can_approve_human_change",
			params: domain.ReviewEligibilityParams{
				ChangeID:                  humanChange.ID,
				ReviewerUserID:            fx.userBob.ID,
				ReviewerAgentID:           nil,
				Decision:                  domain.ReviewDecisionApproved,
				AllowOperatorApproveAgent: true,
				AllowHumanSelfApprove:     false,
			},
			want: domain.ReviewEligibilityAllow,
		},
		{
			name: "operator_can_approve_own_authorized_agent_change",
			params: domain.ReviewEligibilityParams{
				ChangeID:                  fx.change.ID,
				ReviewerUserID:            fx.userAlice.ID,
				ReviewerAgentID:           nil,
				Decision:                  domain.ReviewDecisionApproved,
				AllowOperatorApproveAgent: true,
			},
			want: domain.ReviewEligibilityAllow,
		},
		{
			name: "sensitive_path_requires_independent_human",
			params: domain.ReviewEligibilityParams{
				ChangeID:                  fx.change.ID,
				ReviewerUserID:            fx.userAlice.ID,
				ReviewerAgentID:           nil,
				Decision:                  domain.ReviewDecisionApproved,
				AllowOperatorApproveAgent: true,
				RequiresIndependentHuman:  true,
			},
			want: domain.ReviewEligibilityDenyRequiresIndependentHumanApprover,
		},
		{
			name: "tainted_origin_requires_explicit_acknowledgement",
			params: domain.ReviewEligibilityParams{
				ChangeID:                  taintedChange.ID,
				ReviewerUserID:            fx.userAlice.ID,
				ReviewerAgentID:           nil,
				Decision:                  domain.ReviewDecisionApproved,
				AllowOperatorApproveAgent: true,
				AcknowledgeTaintedOrigin:  false,
			},
			want: domain.ReviewEligibilityDenyTaintedOriginAckRequired,
		},
		{
			name: "tainted_origin_allowed_with_explicit_acknowledgement",
			params: domain.ReviewEligibilityParams{
				ChangeID:                  taintedChange.ID,
				ReviewerUserID:            fx.userAlice.ID,
				ReviewerAgentID:           nil,
				Decision:                  domain.ReviewDecisionApproved,
				AllowOperatorApproveAgent: true,
				AcknowledgeTaintedOrigin:  true,
			},
			want: domain.ReviewEligibilityAllow,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := st.CheckReviewEligibility(ctx, tc.params)
			if err != nil {
				t.Fatalf("CheckReviewEligibility: %v", err)
			}
			if res.Verdict != tc.want {
				t.Fatalf("verdict = %s, want %s", res.Verdict, tc.want)
			}
		})
	}

	// SubmitReviewDecision must reject agent approved at domain guard as well.
	err := st.SubmitReviewDecision(ctx, &domain.ReviewDecision{
		ID:               domain.MustNewID(),
		RepoID:           fx.repo.ID,
		ChangeID:         fx.change.ID,
		ChangeRevisionID: fx.rev.ID,
		ReviewerUserID:   fx.userAlice.ID,
		ReviewerAgentID:  &fx.agentRev.ID,
		Decision:         domain.ReviewDecisionApproved,
		ApprovedTreeSHA:  fx.rev.TreeSHA,
		CreatedAt:        ts,
		UpdatedAt:        ts,
	}, domain.ReviewApproved)
	if !errors.Is(err, domain.ErrSelfApprovalForbidden) {
		t.Fatalf("expected ErrSelfApprovalForbidden for agent approve, got: %v", err)
	}
}

func TestMergeGateAndDecisionSuperseding(t *testing.T) {
	ctx := context.Background()
	st, cfg := openTestStore(t)
	fx := seedFixtures(t, st)
	ts := domain.NowUTC()

	gateParams := domain.MergeGateParams{
		StackID:                   fx.stack.ID,
		AllowOperatorApproveAgent: true,
		AllowHumanSelfApprove:     false,
		RequiresIndependentHuman:  false,
		RequireVerification:       true,
		RequirePlanGate:           true,
	}

	// Initially missing human approval and verification bundle -> gate must fail.
	res, err := st.EvaluateMergeGate(ctx, gateParams)
	if err != nil {
		t.Fatalf("EvaluateMergeGate(initial): %v", err)
	}
	if res.Passed || res.Changes[0].HasValidHumanApproval || res.Changes[0].HasLatestPassedVerification {
		t.Fatalf("expected initial gate failure, got: %+v", res)
	}

	// 1. Independent review bot requests changes -> later human Alice approves (superseding or overriding;
	// bot's active changes_requested blocks merge until bot updates or is superseded!).
	err = st.SubmitReviewDecision(ctx, &domain.ReviewDecision{
		ID:               domain.MustNewID(),
		RepoID:           fx.repo.ID,
		ChangeID:         fx.change.ID,
		ChangeRevisionID: fx.rev.ID,
		ReviewerUserID:   fx.userAlice.ID,
		ReviewerAgentID:  &fx.agentRev.ID,
		Decision:         domain.ReviewDecisionChangesRequested,
		ApprovedTreeSHA:  fx.rev.TreeSHA,
		Body:             "Fix missing length check",
		CreatedAt:        ts,
		UpdatedAt:        ts,
	}, domain.ReviewChangesRequested)
	if err != nil {
		t.Fatalf("SubmitReviewDecision(bot changes_requested): %v", err)
	}

	// 2. Human Alice approves, and bot later clears its finding to commented (superseding its own changes_requested).
	err = st.SubmitReviewDecision(ctx, &domain.ReviewDecision{
		ID:               domain.MustNewID(),
		RepoID:           fx.repo.ID,
		ChangeID:         fx.change.ID,
		ChangeRevisionID: fx.rev.ID,
		ReviewerUserID:   fx.userAlice.ID,
		Decision:         domain.ReviewDecisionApproved,
		ApprovedTreeSHA:  fx.rev.TreeSHA,
		Body:             "LGTM after fix",
		CreatedAt:        ts,
		UpdatedAt:        ts,
	}, domain.ReviewApproved)
	if err != nil {
		t.Fatalf("SubmitReviewDecision(alice approve): %v", err)
	}

	res, err = st.EvaluateMergeGate(ctx, gateParams)
	if err != nil {
		t.Fatalf("EvaluateMergeGate(bot still blocking): %v", err)
	}
	if res.Passed || !res.Changes[0].HasValidHumanApproval || res.Changes[0].NoBlockingChangesRequested {
		t.Fatalf("expected active bot changes_requested to block merge, got: %+v", res)
	}

	// Bot supersedes its changes_requested with commented.
	err = st.SubmitReviewDecision(ctx, &domain.ReviewDecision{
		ID:               domain.MustNewID(),
		RepoID:           fx.repo.ID,
		ChangeID:         fx.change.ID,
		ChangeRevisionID: fx.rev.TreeSHA,
		ReviewerUserID:   fx.userAlice.ID,
		ReviewerAgentID:  &fx.agentRev.ID,
		Decision:         domain.ReviewDecisionCommented,
		ApprovedTreeSHA:  fx.rev.TreeSHA,
		Body:             "Issue addressed",
		CreatedAt:        ts,
		UpdatedAt:        ts,
	}, domain.ReviewApproved)
	// Wait: ChangeRevisionID must exist for FK! Use fx.rev.ID!
	if err == nil {
		t.Fatalf("expected FK failure for invalid ChangeRevisionID")
	}

	err = st.SubmitReviewDecision(ctx, &domain.ReviewDecision{
		ID:               domain.MustNewID(),
		RepoID:           fx.repo.ID,
		ChangeID:         fx.change.ID,
		ChangeRevisionID: fx.rev.ID,
		ReviewerUserID:   fx.userAlice.ID,
		ReviewerAgentID:  &fx.agentRev.ID,
		Decision:         domain.ReviewDecisionCommented,
		ApprovedTreeSHA:  fx.rev.TreeSHA,
		Body:             "Issue addressed",
		CreatedAt:        ts,
		UpdatedAt:        ts,
	}, domain.ReviewApproved)
	if err != nil {
		t.Fatalf("SubmitReviewDecision(bot commented): %v", err)
	}

	// Add an open blocking comment -> blocks merge until resolved.
	sideHead := domain.CommentSideHead
	lineStart := 10
	lineEnd := 12
	comm := &domain.ReviewComment{
		ID:               domain.MustNewID(),
		RepoID:           fx.repo.ID,
		ChangeID:         fx.change.ID,
		ChangeRevisionID: fx.rev.ID,
		AuthorUserID:     fx.userBob.ID,
		Side:             &sideHead,
		LineStart:        &lineStart,
		LineEnd:          &lineEnd,
		BodyMarkdown:     "Check bounds",
		Severity:         domain.CommentSeverityBlocking,
		Status:           domain.CommentStatusOpen,
		CreatedAt:        ts,
		UpdatedAt:        ts,
	}
	if err := st.CreateReviewComment(ctx, comm); err != nil {
		t.Fatalf("CreateReviewComment: %v", err)
	}

	// Add VerificationBundle: first failed, then passed for the same tree_sha.
	failCode := 1
	if err := st.CreateVerificationBundle(ctx, &domain.VerificationBundle{
		ID:                domain.MustNewID(),
		RepoID:            fx.repo.ID,
		StackID:           fx.stack.ID,
		ChangeID:          fx.change.ID,
		ChangeRevisionID:  fx.rev.ID,
		CommitSHA:         fx.rev.CommitSHA,
		TreeSHA:           fx.rev.TreeSHA,
		RunnerKind:        domain.RunnerRootlessContainer,
		Status:            domain.VerificationFailed,
		NetworkPolicy:     domain.NetworkPolicyNone,
		Command:           []string{"go", "test"},
		ExitCode:          &failCode,
		SASTSummaryJSON:   "{}",
		Artifacts:         []domain.VerificationArtifact{},
		AttestationFormat: domain.AttestationNone,
		CreatedAt:         ts,
		UpdatedAt:         ts,
	}); err != nil {
		t.Fatalf("CreateVerificationBundle(failed): %v", err)
	}

	passCode := 0
	if err := st.CreateVerificationBundle(ctx, &domain.VerificationBundle{
		ID:                domain.MustNewID(),
		RepoID:            fx.repo.ID,
		StackID:           fx.stack.ID,
		ChangeID:          fx.change.ID,
		ChangeRevisionID:  fx.rev.ID,
		CommitSHA:         fx.rev.CommitSHA,
		TreeSHA:           fx.rev.TreeSHA,
		RunnerKind:        domain.RunnerDagger,
		Status:            domain.VerificationPassed,
		NetworkPolicy:     domain.NetworkPolicyNone,
		Command:           []string{"go", "test"},
		ExitCode:          &passCode,
		SASTSummaryJSON:   "{}",
		Artifacts:         []domain.VerificationArtifact{},
		AttestationFormat: domain.AttestationNone,
		CreatedAt:         domain.NowUTC(),
		UpdatedAt:         domain.NowUTC(),
	}); err != nil {
		t.Fatalf("CreateVerificationBundle(passed): %v", err)
	}

	res, err = st.EvaluateMergeGate(ctx, gateParams)
	if err != nil {
		t.Fatalf("EvaluateMergeGate(open blocking comment): %v", err)
	}
	if res.Passed || res.Changes[0].NoOpenBlockingComments || !res.Changes[0].HasLatestPassedVerification {
		t.Fatalf("expected blocking comment to fail gate while verification passes, got: %+v", res)
	}

	// Resolve blocking comment -> Merge Gate MUST now pass!
	if err := st.ResolveReviewComment(ctx, comm.ID, fx.userBob.ID, domain.NowUTC()); err != nil {
		t.Fatalf("ResolveReviewComment: %v", err)
	}

	res, err = st.EvaluateMergeGate(ctx, gateParams)
	if err != nil {
		t.Fatalf("EvaluateMergeGate(pass): %v", err)
	}
	if !res.Passed {
		t.Fatalf("expected merge gate to pass, got: %+v", res)
	}

	// Simulate pure server rebase (new commit_sha, SAME tree_sha) -> approval & verification MUST remain valid!
	rev2 := &domain.ChangeRevision{
		ID:               domain.MustNewID(),
		RepoID:           fx.repo.ID,
		ChangeID:         fx.change.ID,
		RevisionNo:       2,
		CommitSHA:        "4444444444444444444444444444444444444444",
		TreeSHA:          fx.rev.TreeSHA,
		ParentCommitSHAs: []string{"5555555555555555555555555555555555555555"},
		OperatorID:       fx.userAlice.ID,
		AgentIdentityID:  &fx.agentCode.ID,
		ChangeSource:     domain.ChangeSourceServerRebase,
		ConflictState:    domain.ConflictClean,
		CommitMessage:    "Rebased cleanly",
		TouchedPaths:     []string{"internal/auth/token.go"},
		ProvenanceJSON:   "{}",
		CreatedAt:        domain.NowUTC(),
	}
	if err := st.CreateChangeRevision(ctx, rev2); err != nil {
		t.Fatalf("CreateChangeRevision(rev2): %v", err)
	}
	fx.change.CurrentRevisionID = &rev2.ID
	fx.change.CurrentRevisionNo = 2
	fx.change.CurrentCommitSHA = rev2.CommitSHA
	if err := st.UpdateChange(ctx, fx.change); err != nil {
		t.Fatalf("UpdateChange(rev2): %v", err)
	}
	res, err = st.EvaluateMergeGate(ctx, gateParams)
	if err != nil || !res.Passed {
		t.Fatalf("expected merge gate to preserve approval & verification across tree-identical rebase: res=%+v err=%v", res, err)
	}

	// Verify audit_events triggers directly via raw SQLite connection against the same WAL file.
	if err := st.AppendAuditEvent(ctx, &domain.AuditEvent{
		ID:           domain.MustNewID(),
		RepoID:       &fx.repo.ID,
		EventType:    "stack.ready",
		Severity:     domain.AuditSeverityInfo,
		ResourceType: "change_stack",
		ResourceID:   &fx.stack.ID,
		Outcome:      domain.AuditOutcomeSucceeded,
		MetadataJSON: "{}",
		CreatedAt:    domain.NowUTC(),
	}); err != nil {
		t.Fatalf("AppendAuditEvent: %v", err)
	}

	rawDB, err := sql.Open("sqlite", cfg.DBPath()+"?_pragma=foreign_keys(ON)&_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatalf("sql.Open rawDB: %v", err)
	}
	defer rawDB.Close()

	if _, err := rawDB.Exec(`DELETE FROM audit_events`); err == nil {
		t.Fatalf("expected trigger trg_audit_events_no_delete to block DELETE")
	}
	if _, err := rawDB.Exec(`UPDATE audit_events SET outcome = 'denied'`); err == nil {
		t.Fatalf("expected trigger trg_audit_events_no_content_update to block content UPDATE")
	}
	// Deleting repository must cascade ON DELETE SET NULL onto audit_events.repo_id without trigger error.
	if _, err := rawDB.Exec(`DELETE FROM repositories WHERE id = ?`, fx.repo.ID); err != nil {
		t.Fatalf("expected repository delete with audit_events ON DELETE SET NULL to succeed, got: %v", err)
	}
	var nullRepoCount int
	if err := rawDB.QueryRow(`SELECT COUNT(1) FROM audit_events WHERE repo_id IS NULL`).Scan(&nullRepoCount); err != nil || nullRepoCount == 0 {
		t.Fatalf("expected audit_events.repo_id IS NULL after repo delete, count=%d err=%v", nullRepoCount, err)
	}
}
