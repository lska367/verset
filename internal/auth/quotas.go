package auth

import (
	"context"
	"fmt"

	"github.com/lska367/verset/internal/domain"
)

// CheckCostQuota enforces a capability token's MaxCostUSD budget against accumulated agent_runs spend.
// When tok is nil, tok.MaxCostUSD is nil or <= 0, or qStore is nil, the check succeeds.
// Returns domain.ErrQuotaCostExceeded when accumulated spend >= *tok.MaxCostUSD.
func CheckCostQuota(ctx context.Context, qStore domain.QuotaStore, tok *domain.CapabilityToken) error {
	return CheckCostQuotaWithDelta(ctx, qStore, tok, 0)
}

// CheckCostQuotaWithDelta enforces a capability token's MaxCostUSD budget taking an optional
// pending cost delta into account.
// Returns domain.ErrQuotaCostExceeded when accumulated spend >= *tok.MaxCostUSD or
// when deltaUSD > 0 pushes accumulated spend strictly above *tok.MaxCostUSD.
func CheckCostQuotaWithDelta(ctx context.Context, qStore domain.QuotaStore, tok *domain.CapabilityToken, deltaUSD float64) error {
	if tok == nil || tok.MaxCostUSD == nil || *tok.MaxCostUSD <= 0 {
		return nil
	}
	if qStore == nil {
		return nil
	}
	spent, err := qStore.SumAgentRunCostForToken(ctx, tok.ID)
	if err != nil {
		return err
	}
	limit := *tok.MaxCostUSD
	if spent >= limit {
		return fmt.Errorf("%w: token %s accumulated cost $%.4f reached max_cost_usd limit $%.4f",
			domain.ErrQuotaCostExceeded, tok.ID, spent, limit)
	}
	if deltaUSD > 0 && spent+deltaUSD > limit {
		return fmt.Errorf("%w: token %s projected cost $%.4f exceeds max_cost_usd limit $%.4f",
			domain.ErrQuotaCostExceeded, tok.ID, spent+deltaUSD, limit)
	}
	return nil
}

// CheckSandboxQuota enforces a capability token's MaxConcurrentSandboxes limit against active
// (pending) verification bundles triggered by the token.
// When tok is nil, tok.MaxConcurrentSandboxes <= 0, or qStore is nil, the check succeeds.
// Returns domain.ErrQuotaSandboxExceeded when active count >= tok.MaxConcurrentSandboxes.
func CheckSandboxQuota(ctx context.Context, qStore domain.QuotaStore, tok *domain.CapabilityToken) error {
	if tok == nil || tok.MaxConcurrentSandboxes <= 0 {
		return nil
	}
	if qStore == nil {
		return nil
	}
	active, err := qStore.CountActiveVerificationsForToken(ctx, tok.ID)
	if err != nil {
		return err
	}
	if active >= tok.MaxConcurrentSandboxes {
		return fmt.Errorf("%w: token %s has %d active verification sandboxes (max_concurrent_sandboxes=%d)",
			domain.ErrQuotaSandboxExceeded, tok.ID, active, tok.MaxConcurrentSandboxes)
	}
	return nil
}

// CheckCostQuota loads tokenID from TokenService's TokenStore and enforces MaxCostUSD
// whenever the underlying store implements domain.QuotaStore.
func (s *TokenService) CheckCostQuota(ctx context.Context, tokenID string) error {
	qStore := s.resolveQuotaStore()
	if qStore == nil || s.tokens == nil {
		return nil
	}
	if !domain.ValidateUUIDv7(tokenID) {
		return fmt.Errorf("%w: invalid token_id %q", domain.ErrInvalidInput, tokenID)
	}
	tok, err := s.tokens.GetTokenByID(ctx, tokenID)
	if err != nil {
		return err
	}
	return CheckCostQuota(ctx, qStore, tok)
}

// CheckSandboxQuota loads tokenID from TokenService's TokenStore and enforces MaxConcurrentSandboxes
// whenever the underlying store implements domain.QuotaStore.
func (s *TokenService) CheckSandboxQuota(ctx context.Context, tokenID string) error {
	qStore := s.resolveQuotaStore()
	if qStore == nil || s.tokens == nil {
		return nil
	}
	if !domain.ValidateUUIDv7(tokenID) {
		return fmt.Errorf("%w: invalid token_id %q", domain.ErrInvalidInput, tokenID)
	}
	tok, err := s.tokens.GetTokenByID(ctx, tokenID)
	if err != nil {
		return err
	}
	return CheckSandboxQuota(ctx, qStore, tok)
}

func (s *TokenService) resolveQuotaStore() domain.QuotaStore {
	if s.quotas != nil {
		return s.quotas
	}
	if q, ok := s.tokens.(domain.QuotaStore); ok {
		return q
	}
	if q, ok := s.runs.(domain.QuotaStore); ok {
		return q
	}
	if q, ok := s.verifications.(domain.QuotaStore); ok {
		return q
	}
	return nil
}
