package domain

import (
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestUUIDv7GenerationAndMonotonicity(t *testing.T) {
	const count = 2000
	prev := ""
	for i := 0; i < count; i++ {
		id, err := NewID()
		if err != nil {
			t.Fatalf("NewID() error at %d: %v", i, err)
		}
		if !ValidateUUIDv7(id) {
			t.Fatalf("ValidateUUIDv7(%q) = false", id)
		}
		if prev != "" && id <= prev {
			t.Fatalf("UUIDv7 not strictly monotonic at %d: prev=%q cur=%q", i, prev, id)
		}
		prev = id
	}

	mustID := MustNewID()
	if !ValidateUUIDv7(mustID) {
		t.Fatalf("MustNewID() returned invalid UUIDv7 %q", mustID)
	}

	// Verify concurrent NewID calls never duplicate and remain valid UUIDv7.
	const workers = 8
	const perWorker = 100
	var wg sync.WaitGroup
	results := make(chan string, workers*perWorker)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < perWorker; j++ {
				results <- MustNewID()
			}
		}()
	}
	wg.Wait()
	close(results)

	seen := make(map[string]struct{}, workers*perWorker)
	for id := range results {
		if !ValidateUUIDv7(id) {
			t.Fatalf("concurrent MustNewID() invalid: %q", id)
		}
		if _, dup := seen[id]; dup {
			t.Fatalf("duplicate UUIDv7 generated: %q", id)
		}
		seen[id] = struct{}{}
	}
}

func TestValidateUUIDv7RejectsInvalid(t *testing.T) {
	validV7 := MustNewID()
	invalidCases := []string{
		"",
		"not-a-uuid",
		strings.ToUpper(validV7),
		strings.ReplaceAll(validV7, "-", ""),
		"01945c1a-8e34-4a12-9c10-4b23f8a91201", // UUIDv4
		"01945c1a-8e34-1a12-9c10-4b23f8a91201", // UUIDv1
		"01945c1a-8e34-7a12-dc10-4b23f8a91201", // invalid variant 'd' (1101)
		"01945c1a-8e34-7a12-0c10-4b23f8a91201", // NCS variant '0'
	}
	for _, tc := range invalidCases {
		if ValidateUUIDv7(tc) {
			t.Errorf("ValidateUUIDv7(%q) = true, want false", tc)
		}
	}
}

func TestUTCFormattingAndParsing(t *testing.T) {
	nowStr := NowUTC()
	if len(nowStr) != len(UTCLayout) || !strings.HasSuffix(nowStr, "Z") {
		t.Fatalf("NowUTC() = %q, unexpected layout", nowStr)
	}
	parsed, err := ParseUTC(nowStr)
	if err != nil {
		t.Fatalf("ParseUTC(%q) error: %v", nowStr, err)
	}
	if FormatUTC(parsed) != nowStr {
		t.Errorf("FormatUTC(ParseUTC(%q)) = %q", nowStr, FormatUTC(parsed))
	}

	// Second-precision UTC RFC3339 is also valid UTC.
	if ts, err := ParseUTC("2026-12-12T19:45:00Z"); err != nil || ts.Location() != time.UTC {
		t.Errorf("ParseUTC second precision failed: ts=%v err=%v", ts, err)
	}

	// Non-UTC and malformed timestamps must be rejected.
	badTimestamps := []string{
		"",
		"2026-12-12 19:45:00Z",
		"2026-12-12T19:45:00+08:00",
		"2026-12-12T19:45:00-05:00",
		"2026-12-12t19:45:00z",
		"2026-12-12T19:45:00",
		"not-a-timestamp",
	}
	for _, s := range badTimestamps {
		if _, err := ParseUTC(s); err == nil {
			t.Errorf("ParseUTC(%q) expected error, got nil", s)
		}
	}
}

func TestValidateJJChangeID(t *testing.T) {
	valid := []string{
		"kkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkk",
		"zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz",
		"klmnopqrstuvwxyzklmnopqrstuvwxyz",
	}
	for _, id := range valid {
		if !ValidateJJChangeID(id) {
			t.Errorf("ValidateJJChangeID(%q) = false, want true", id)
		}
	}

	invalid := []string{
		"",
		"klmnopqrstuvwxyz",                  // 16 chars (too short)
		"kkkkkkkkkkkkkkkkkkkkkkkkkkkkkkk",   // 31 chars
		"kkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkk", // 33 chars
		"KLMNOPQRSTUVWXYZKLMNOPQRSTUVWXYZ",  // uppercase
		"akmnopqrstuvwxyzklmnopqrstuvwxyz",  // 'a' outside k-z
		"jkmnopqrstuvwxyzklmnopqrstuvwxyz",  // 'j' outside k-z
		"0123456789abcdef0123456789abcdef",  // standard hex
		"klmnopqrstuvwxyz-lmnopqrstuvwxyz",  // hyphen
	}
	for _, id := range invalid {
		if ValidateJJChangeID(id) {
			t.Errorf("ValidateJJChangeID(%q) = true, want false", id)
		}
	}
}

func TestAllEnumsValid(t *testing.T) {
	assertValidSet(t, "IntentStatus",
		[]IntentStatus{IntentDraft, IntentPlanPending, IntentPlanApproved, IntentInProgress, IntentCompleted, IntentAbandoned},
		[]IntentStatus{"", "unknown", "DRAFT"},
	)
	assertValidSet(t, "StackStatus",
		[]StackStatus{StackOpen, StackMerging, StackMerged, StackClosed},
		[]StackStatus{"", "pending", "OPEN"},
	)
	assertValidSet(t, "ConflictState",
		[]ConflictState{ConflictClean, ConflictConflicted},
		[]ConflictState{"", "dirty"},
	)
	assertValidSet(t, "ReviewState",
		[]ReviewState{ReviewPending, ReviewChangesRequested, ReviewApproved, ReviewMerged},
		[]ReviewState{"", "rejected"},
	)
	assertValidSet(t, "VerificationStatus",
		[]VerificationStatus{VerificationPending, VerificationPassed, VerificationFailed, VerificationFlaky},
		[]VerificationStatus{"", "running"},
	)
	assertValidSet(t, "RunnerKind",
		[]RunnerKind{RunnerRootlessContainer, RunnerDagger, RunnerExternalWebhook},
		[]RunnerKind{"", "firecracker"},
	)
	assertValidSet(t, "UserRole",
		[]UserRole{UserRoleAdmin, UserRoleMember, UserRoleViewer},
		[]UserRole{"", "owner"},
	)
	assertValidSet(t, "AgentKind",
		[]AgentKind{AgentKindLocalCLI, AgentKindIDEAgent, AgentKindCloudRunner, AgentKindReviewBot, AgentKindHealer, AgentKindExternalA2A},
		[]AgentKind{"", "bot"},
	)
	assertValidSet(t, "TokenKind",
		[]TokenKind{TokenKindAgentCapability, TokenKindHumanCLIPAT},
		[]TokenKind{"", "human_pat", "oauth"},
	)
	assertValidSet(t, "TokenPrefix",
		[]TokenPrefix{TokenPrefixAgentCapability, TokenPrefixHumanCLIPAT},
		[]TokenPrefix{"", "afc_", "afp_"},
	)
	assertValidSet(t, "TaintState",
		[]TaintState{TaintClean, TaintTainted, TaintQuarantined},
		[]TaintState{"", "dirty"},
	)
	assertValidSet(t, "ReviewDecisionValue",
		[]ReviewDecisionValue{ReviewDecisionApproved, ReviewDecisionChangesRequested, ReviewDecisionCommented},
		[]ReviewDecisionValue{"", "rejected"},
	)
	assertValidSet(t, "PlanDecisionValue",
		[]PlanDecisionValue{PlanDecisionApprove, PlanDecisionRequestRevision, PlanDecisionAbandon},
		[]PlanDecisionValue{"", "reject"},
	)
	assertValidSet(t, "Scope",
		[]Scope{ScopeReadRepo, ScopeReadExternalContext, ScopeWriteIntentPlan, ScopeWriteChanges, ScopeExecVerify, ScopeWriteTelemetry, ScopeWriteReviewFeedback},
		[]Scope{"", "admin:all", "trigger:verification"},
	)
	assertValidSet(t, "TrustTier",
		[]TrustTier{TrustTierTrustedLocal, TrustTierUntrustedExternal},
		[]TrustTier{"", "public"},
	)
	assertValidSet(t, "RepoVisibility",
		[]RepoVisibility{VisibilityPublic, VisibilityInternal, VisibilityPrivate},
		[]RepoVisibility{"", "secret"},
	)
	assertValidSet(t, "MirrorAuthKind",
		[]MirrorAuthKind{MirrorAuthNone, MirrorAuthHTTPSTokenEnv, MirrorAuthSSHKeyPath},
		[]MirrorAuthKind{"", "plaintext"},
	)
	assertValidSet(t, "MirrorSyncStatus",
		[]MirrorSyncStatus{MirrorSyncNever, MirrorSyncSyncing, MirrorSyncOK, MirrorSyncFailed},
		[]MirrorSyncStatus{"", "pending"},
	)
	assertValidSet(t, "IntentOriginKind",
		[]IntentOriginKind{IntentOriginWebUI, IntentOriginMCP, IntentOriginExternalIssue, IntentOriginSpecFile, IntentOriginImplicitGitPush},
		[]IntentOriginKind{"", "cli"},
	)
	assertValidSet(t, "StackSourceKind",
		[]StackSourceKind{StackSourceGitPush, StackSourceAGit, StackSourceJJSync, StackSourceMCP, StackSourceMirror},
		[]StackSourceKind{"", "web"},
	)
	assertValidSet(t, "AgentRunStatus",
		[]AgentRunStatus{AgentRunPlanning, AgentRunRunning, AgentRunWaitingHITL, AgentRunCompleted, AgentRunFailed, AgentRunAborted},
		[]AgentRunStatus{"", "queued"},
	)
	assertValidSet(t, "TrajectoryFormat",
		[]TrajectoryFormat{TrajectoryOTelGenAIJSONL, TrajectoryAgentTraceJSON, TrajectoryRawText},
		[]TrajectoryFormat{"", "markdown"},
	)
	assertValidSet(t, "ChangeSource",
		[]ChangeSource{ChangeSourceGitPush, ChangeSourceAGit, ChangeSourceJJSync, ChangeSourceMCP, ChangeSourceServerRebase, ChangeSourceMirrorSync},
		[]ChangeSource{"", "webhook"},
	)
	assertValidSet(t, "CommentSide",
		[]CommentSide{CommentSideBase, CommentSideHead},
		[]CommentSide{"", "left"},
	)
	assertValidSet(t, "CommentSeverity",
		[]CommentSeverity{CommentSeverityInfo, CommentSeveritySuggestion, CommentSeverityBlocking},
		[]CommentSeverity{"", "critical"},
	)
	assertValidSet(t, "CommentStatus",
		[]CommentStatus{CommentStatusOpen, CommentStatusResolved, CommentStatusOutdated},
		[]CommentStatus{"", "closed"},
	)
	assertValidSet(t, "NetworkPolicy",
		[]NetworkPolicy{NetworkPolicyNone, NetworkPolicyAllowlistProxy},
		[]NetworkPolicy{"", "open"},
	)
	assertValidSet(t, "AttestationFormat",
		[]AttestationFormat{AttestationNone, AttestationInTotoDSSEV1},
		[]AttestationFormat{"", "pgp"},
	)
	assertValidSet(t, "ContextIndexKind",
		[]ContextIndexKind{ContextIndexTreeSitterRepoMap, ContextIndexRepoMemory, ContextIndexSCIPGraph, ContextIndexZoektShard},
		[]ContextIndexKind{"", "lsp"},
	)
	assertValidSet(t, "ContextSnapshotStatus",
		[]ContextSnapshotStatus{ContextSnapshotBuilding, ContextSnapshotReady, ContextSnapshotFailed, ContextSnapshotStale},
		[]ContextSnapshotStatus{"", "pending"},
	)
	assertValidSet(t, "AuditSeverity",
		[]AuditSeverity{AuditSeverityInfo, AuditSeverityWarning, AuditSeveritySecurityBlock, AuditSeverityCritical},
		[]AuditSeverity{"", "debug"},
	)
	assertValidSet(t, "AuditOutcome",
		[]AuditOutcome{AuditOutcomeAllowed, AuditOutcomeDenied, AuditOutcomeSucceeded, AuditOutcomeFailed},
		[]AuditOutcome{"", "skipped"},
	)
	assertValidSet(t, "OrgRole",
		[]OrgRole{OrgRoleOwner, OrgRoleMaintainer, OrgRoleMember},
		[]OrgRole{"", "admin", "guest"},
	)
	assertValidSet(t, "TeamRole",
		[]TeamRole{TeamRoleMaintainer, TeamRoleMember},
		[]TeamRole{"", "owner", "admin"},
	)
	assertValidSet(t, "RepoPermission",
		[]RepoPermission{RepoPermissionRead, RepoPermissionTriage, RepoPermissionWrite, RepoPermissionMaintain, RepoPermissionAdmin},
		[]RepoPermission{RepoPermissionNone, "owner", "push"},
	)
	assertValidSet(t, "DiagnosticSeverity",
		[]DiagnosticSeverity{DiagnosticSeverityError, DiagnosticSeverityWarning, DiagnosticSeverityNotice, DiagnosticSeverityInfo},
		[]DiagnosticSeverity{"", "fatal"},
	)
}

func assertValidSet[T interface{ Valid() bool }](t *testing.T, name string, valid []T, invalid []T) {
	t.Helper()
	for _, v := range valid {
		if !v.Valid() {
			t.Errorf("%s(%v).Valid() = false, want true", name, v)
		}
	}
	for _, v := range invalid {
		if v.Valid() {
			t.Errorf("%s(%v).Valid() = true, want false", name, v)
		}
	}
}

func TestStateMachinesExhaustive(t *testing.T) {
	t.Run("IntentStatus", func(t *testing.T) {
		all := []IntentStatus{IntentDraft, IntentPlanPending, IntentPlanApproved, IntentInProgress, IntentCompleted, IntentAbandoned}
		allowed := map[IntentStatus][]IntentStatus{
			IntentDraft:        {IntentPlanPending, IntentInProgress, IntentAbandoned},
			IntentPlanPending:  {IntentPlanApproved, IntentDraft, IntentAbandoned},
			IntentPlanApproved: {IntentInProgress, IntentPlanPending, IntentAbandoned},
			IntentInProgress:   {IntentCompleted, IntentPlanPending, IntentAbandoned},
			IntentCompleted:    {},
			IntentAbandoned:    {},
		}
		for _, from := range all {
			for _, to := range all {
				want := slices.Contains(allowed[from], to)
				if got := CanTransitionIntent(from, to); got != want {
					t.Errorf("CanTransitionIntent(%q, %q) = %v, want %v", from, to, got, want)
				}
			}
		}
		if CanTransitionIntent("invalid", IntentDraft) || CanTransitionIntent(IntentDraft, "invalid") {
			t.Error("CanTransitionIntent should reject invalid enum values")
		}
	})

	t.Run("StackStatus", func(t *testing.T) {
		all := []StackStatus{StackOpen, StackMerging, StackMerged, StackClosed}
		allowed := map[StackStatus][]StackStatus{
			StackOpen:    {StackMerging, StackClosed},
			StackMerging: {StackMerged, StackOpen},
			StackClosed:  {StackOpen},
			StackMerged:  {},
		}
		for _, from := range all {
			for _, to := range all {
				want := slices.Contains(allowed[from], to)
				if got := CanTransitionStack(from, to); got != want {
					t.Errorf("CanTransitionStack(%q, %q) = %v, want %v", from, to, got, want)
				}
			}
		}
		if CanTransitionStack("invalid", StackOpen) || CanTransitionStack(StackOpen, "invalid") {
			t.Error("CanTransitionStack should reject invalid enum values")
		}
	})

	t.Run("ReviewState", func(t *testing.T) {
		all := []ReviewState{ReviewPending, ReviewChangesRequested, ReviewApproved, ReviewMerged}
		allowed := map[ReviewState][]ReviewState{
			ReviewPending:          {ReviewApproved, ReviewChangesRequested},
			ReviewChangesRequested: {ReviewApproved, ReviewPending},
			ReviewApproved:         {ReviewChangesRequested, ReviewPending, ReviewMerged},
			ReviewMerged:           {},
		}
		for _, from := range all {
			for _, to := range all {
				want := slices.Contains(allowed[from], to)
				if got := CanTransitionReview(from, to); got != want {
					t.Errorf("CanTransitionReview(%q, %q) = %v, want %v", from, to, got, want)
				}
			}
		}
		if CanTransitionReview("invalid", ReviewPending) || CanTransitionReview(ReviewPending, "invalid") {
			t.Error("CanTransitionReview should reject invalid enum values")
		}
	})

	t.Run("VerificationStatus", func(t *testing.T) {
		all := []VerificationStatus{VerificationPending, VerificationPassed, VerificationFailed, VerificationFlaky}
		allowed := map[VerificationStatus][]VerificationStatus{
			VerificationPending: {VerificationPassed, VerificationFailed, VerificationFlaky},
			VerificationFailed:  {VerificationFlaky},
			VerificationPassed:  {},
			VerificationFlaky:   {},
		}
		for _, from := range all {
			for _, to := range all {
				want := slices.Contains(allowed[from], to)
				if got := CanTransitionVerification(from, to); got != want {
					t.Errorf("CanTransitionVerification(%q, %q) = %v, want %v", from, to, got, want)
				}
			}
		}
		if CanTransitionVerification("invalid", VerificationPassed) || CanTransitionVerification(VerificationPending, "invalid") {
			t.Error("CanTransitionVerification should reject invalid enum values")
		}
	})
}

func TestDefaultsAndHelpers(t *testing.T) {
	wantGlobs := []string{".git/**", ".jj/**", ".verset/**", ".forge/**", ".github/workflows/**", ".gitlab-ci.yml", "AGENTS.md"}
	if !slices.Equal(DefaultDenyPathGlobs, wantGlobs) {
		t.Errorf("DefaultDenyPathGlobs = %v, want %v", DefaultDenyPathGlobs, wantGlobs)
	}
	if len(TaintedExtraDenyPathGlobs) == 0 {
		t.Fatal("TaintedExtraDenyPathGlobs must not be empty")
	}
	if !slices.Equal(DefaultCapabilityScopes, []Scope{ScopeReadRepo, ScopeWriteChanges}) {
		t.Errorf("DefaultCapabilityScopes = %v", DefaultCapabilityScopes)
	}

	if TaintClean.IsTainted() {
		t.Error("TaintClean.IsTainted() should be false")
	}
	if !TaintTainted.IsTainted() || !TaintQuarantined.IsTainted() {
		t.Error("TaintTainted and TaintQuarantined should report IsTainted() == true")
	}

	agentID := MustNewID()
	repoID := MustNewID()
	maxTok := int64(5000)
	tok := CapabilityToken{
		ID:              MustNewID(),
		TokenKind:       TokenKindAgentCapability,
		TokenPrefix:     TokenPrefixAgentCapability,
		OperatorID:      MustNewID(),
		AgentIdentityID: &agentID,
		RepoID:          &repoID,
		Scopes:          CloneDefaultCapabilityScopes(),
		WritePathGlobs:  []string{"internal/**"},
		DenyPathGlobs:   CloneDefaultDenyPathGlobs(),
		MaxTokens:       &maxTok,
		TaintState:      TaintClean,
		ExpiresAt:       NowUTC(),
	}
	claims := tok.ToClaims("acme/core")
	if claims.IsTainted() {
		t.Error("clean token claims should not be tainted")
	}
	if !claims.HasScope(ScopeReadRepo) || !claims.HasScope(ScopeWriteChanges) || claims.HasScope(ScopeExecVerify) {
		t.Errorf("unexpected claims scopes: %v", claims.Scopes)
	}
	if claims.RepoSlug != "acme/core" || claims.AgentIdentityID != agentID || claims.RepoID != repoID {
		t.Errorf("claims projection mismatch: %+v", claims)
	}

	policy, err := ParseRepoPolicy("{}")
	if err != nil {
		t.Fatalf("ParseRepoPolicy({}) error: %v", err)
	}
	if !policy.AllowOperatorApproveAgent || policy.AllowHumanSelfApprove || !policy.RequirePlanGate || !policy.RequireVerification {
		t.Errorf("unexpected default policy: %+v", policy)
	}
	if _, err := ParseRepoPolicy("{invalid"); err == nil {
		t.Error("ParseRepoPolicy invalid JSON expected error")
	}

	if !(ReviewEligibilityResult{Verdict: ReviewEligibilityAllow}).Allowed() {
		t.Error("ReviewEligibilityAllow should be Allowed()")
	}
	if (ReviewEligibilityResult{Verdict: ReviewEligibilityDenyHumanSelfApproval}).Allowed() {
		t.Error("ReviewEligibilityDenyHumanSelfApproval should not be Allowed()")
	}

	gateCheck := MergeGateChangeCheck{
		IsConflictClean:             true,
		HasValidHumanApproval:       true,
		NoBlockingChangesRequested:  true,
		NoOpenBlockingComments:      true,
		HasLatestPassedVerification: true,
		IntentGateSatisfied:         true,
	}
	if !gateCheck.Passed() {
		t.Error("expected gateCheck.Passed() == true")
	}
	gateCheck.NoOpenBlockingComments = false
	if gateCheck.Passed() {
		t.Error("expected gateCheck.Passed() == false when blocking comment open")
	}

	// RepoPolicy extended fields & EffectiveSecretScanPush.
	if !policy.EffectiveSecretScanPush(true) || policy.EffectiveSecretScanPush(false) {
		t.Error("EffectiveSecretScanPush with nil pointer must inherit globalDefault")
	}
	parsedExt, err := ParseRepoPolicy(`{"read_deny_path_globs":["secrets/**"],"secret_scan_push_enabled":false,"require_attestation_on_merge":true,"require_codeowners":true}`)
	if err != nil {
		t.Fatalf("ParseRepoPolicy(extended) error: %v", err)
	}
	if !slices.Equal(parsedExt.ReadDenyPathGlobs, []string{"secrets/**"}) ||
		parsedExt.EffectiveSecretScanPush(true) ||
		!parsedExt.RequireAttestationOnMerge ||
		!parsedExt.RequireCodeOwners {
		t.Errorf("unexpected extended repo policy: %+v", parsedExt)
	}

	// RepoPermission ordering & OrgRole mapping.
	ordered := []RepoPermission{
		RepoPermissionNone,
		RepoPermissionRead,
		RepoPermissionTriage,
		RepoPermissionWrite,
		RepoPermissionMaintain,
		RepoPermissionAdmin,
	}
	for i := 0; i < len(ordered); i++ {
		for j := 0; j < len(ordered); j++ {
			want := i >= j
			if got := ordered[i].AtLeast(ordered[j]); got != want {
				t.Errorf("%q.AtLeast(%q) = %v, want %v", ordered[i], ordered[j], got, want)
			}
		}
	}
	if MaxRepoPermission(RepoPermissionRead, RepoPermissionMaintain) != RepoPermissionMaintain {
		t.Error("MaxRepoPermission(read, maintain) != maintain")
	}
	if OrgRoleToRepoPermission(OrgRoleOwner) != RepoPermissionAdmin ||
		OrgRoleToRepoPermission(OrgRoleMaintainer) != RepoPermissionMaintain ||
		OrgRoleToRepoPermission(OrgRoleMember) != RepoPermissionRead {
		t.Error("unexpected OrgRoleToRepoPermission mapping")
	}

	// Close/Reopen ChangeStack helpers.
	if !CanCloseStack(StackOpen) || CanCloseStack(StackMerged) || CanCloseStack(StackClosed) {
		t.Error("unexpected CanCloseStack behavior")
	}
	if !CanReopenStack(StackClosed) || CanReopenStack(StackOpen) || CanReopenStack(StackMerged) {
		t.Error("unexpected CanReopenStack behavior")
	}
}
