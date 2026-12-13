package domain

// CanTransitionIntent reports whether transitioning an Intent from -> to is valid
// according to the canonical Phase 1 (v0.1) state machine.
func CanTransitionIntent(from, to IntentStatus) bool {
	if !from.Valid() || !to.Valid() {
		return false
	}
	switch from {
	case IntentDraft:
		return to == IntentPlanPending || to == IntentInProgress || to == IntentAbandoned
	case IntentPlanPending:
		return to == IntentPlanApproved || to == IntentDraft || to == IntentAbandoned
	case IntentPlanApproved:
		return to == IntentInProgress || to == IntentPlanPending || to == IntentAbandoned
	case IntentInProgress:
		return to == IntentCompleted || to == IntentPlanPending || to == IntentAbandoned
	case IntentCompleted, IntentAbandoned:
		return false
	default:
		return false
	}
}

// CanTransitionStack reports whether transitioning a ChangeStack from -> to is valid
// according to the canonical ChangeStack state machine (including Close: open -> closed
// and Reopen: closed -> open).
func CanTransitionStack(from, to StackStatus) bool {
	if !from.Valid() || !to.Valid() {
		return false
	}
	switch from {
	case StackOpen:
		return to == StackMerging || to == StackClosed
	case StackMerging:
		return to == StackMerged || to == StackOpen
	case StackClosed:
		return to == StackOpen
	case StackMerged:
		return false
	default:
		return false
	}
}

// CanCloseStack reports whether a ChangeStack in state `from` may be closed (open -> closed).
func CanCloseStack(from StackStatus) bool {
	return CanTransitionStack(from, StackClosed)
}

// CanReopenStack reports whether a ChangeStack in state `from` may be reopened (closed -> open).
func CanReopenStack(from StackStatus) bool {
	return from == StackClosed && CanTransitionStack(from, StackOpen)
}

// CanTransitionReview reports whether transitioning a Change's review_state from -> to
// is valid according to the canonical Phase 1 (v0.1) state machine.
func CanTransitionReview(from, to ReviewState) bool {
	if !from.Valid() || !to.Valid() {
		return false
	}
	switch from {
	case ReviewPending:
		return to == ReviewApproved || to == ReviewChangesRequested
	case ReviewChangesRequested:
		return to == ReviewApproved || to == ReviewPending
	case ReviewApproved:
		return to == ReviewChangesRequested || to == ReviewPending || to == ReviewMerged
	case ReviewMerged:
		return false
	default:
		return false
	}
}

// CanTransitionVerification reports whether transitioning a VerificationBundle from -> to
// is valid according to the canonical Phase 1 (v0.1) state machine.
func CanTransitionVerification(from, to VerificationStatus) bool {
	if !from.Valid() || !to.Valid() {
		return false
	}
	switch from {
	case VerificationPending:
		return to == VerificationPassed || to == VerificationFailed || to == VerificationFlaky
	case VerificationFailed:
		return to == VerificationFlaky
	case VerificationPassed, VerificationFlaky:
		return false
	default:
		return false
	}
}
