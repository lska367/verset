package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/verset-dev/verset/internal/domain"
)

const (
	// RawTokenEntropyBytes is the number of cryptographic random bytes in a minted bearer token.
	RawTokenEntropyBytes = 32

	minEncodedBodyLen = 43 // base64url(32 bytes) without padding
)

// GenerateToken mints a new cryptographically random bearer token with the given
// canonical prefix (vsc_ or vsp_), returning the one-time plaintext token,
// redacted display hint, and SHA-256 hex digest.
func GenerateToken(prefix domain.TokenPrefix) (plaintext string, hint string, sha256Hex string, err error) {
	if !prefix.Valid() {
		return "", "", "", fmt.Errorf("%w: unsupported token prefix %q", domain.ErrInvalidInput, prefix)
	}
	raw := make([]byte, RawTokenEntropyBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", "", "", fmt.Errorf("auth: read random bytes: %w", err)
	}
	encoded := base64.RawURLEncoding.EncodeToString(raw)
	plaintext = string(prefix) + encoded
	hint = BuildTokenHint(plaintext)
	sha256Hex = HashToken(plaintext)
	return plaintext, hint, sha256Hex, nil
}

// HashToken returns the lowercase hexadecimal SHA-256 digest of a plaintext token.
func HashToken(plaintext string) string {
	sum := sha256.Sum256([]byte(plaintext))
	return hex.EncodeToString(sum[:])
}

// VerifyTokenHash checks plaintext against expectedSHA256Hex in constant time.
func VerifyTokenHash(plaintext, expectedSHA256Hex string) bool {
	if plaintext == "" || len(expectedSHA256Hex) != sha256.Size*2 {
		return false
	}
	expectedBytes, err := hex.DecodeString(expectedSHA256Hex)
	if err != nil || len(expectedBytes) != sha256.Size {
		return false
	}
	actual := sha256.Sum256([]byte(plaintext))
	return subtle.ConstantTimeCompare(actual[:], expectedBytes) == 1
}

// BuildTokenHint produces a redacted display snippet (for example "vsc_9kL2...aB9d").
func BuildTokenHint(plaintext string) string {
	if len(plaintext) <= 12 {
		return plaintext
	}
	return plaintext[:8] + "..." + plaintext[len(plaintext)-4:]
}

// ClassifyTokenPrefix validates the structural token format and maps its prefix
// to the canonical TokenPrefix and TokenKind.
func ClassifyTokenPrefix(plaintext string) (domain.TokenPrefix, domain.TokenKind, error) {
	var prefix domain.TokenPrefix
	var kind domain.TokenKind

	switch {
	case strings.HasPrefix(plaintext, string(domain.TokenPrefixAgentCapability)):
		prefix = domain.TokenPrefixAgentCapability
		kind = domain.TokenKindAgentCapability
	case strings.HasPrefix(plaintext, string(domain.TokenPrefixHumanCLIPAT)):
		prefix = domain.TokenPrefixHumanCLIPAT
		kind = domain.TokenKindHumanCLIPAT
	default:
		return "", "", fmt.Errorf("%w: unrecognized token prefix", domain.ErrTokenInvalid)
	}

	body := strings.TrimPrefix(plaintext, string(prefix))
	if len(body) < minEncodedBodyLen {
		return "", "", fmt.Errorf("%w: token length too short", domain.ErrTokenInvalid)
	}
	if _, err := base64.RawURLEncoding.DecodeString(body); err != nil {
		return "", "", fmt.Errorf("%w: malformed token payload", domain.ErrTokenInvalid)
	}
	return prefix, kind, nil
}

// ExtractBearerToken extracts the bearer secret from an HTTP Authorization header.
func ExtractBearerToken(authHeader string) (string, error) {
	trimmed := strings.TrimSpace(authHeader)
	if trimmed == "" {
		return "", fmt.Errorf("%w: missing authorization header", domain.ErrTokenInvalid)
	}
	scheme, rest, ok := strings.Cut(trimmed, " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return "", fmt.Errorf("%w: authorization scheme must be Bearer", domain.ErrTokenInvalid)
	}
	token := strings.TrimSpace(rest)
	if token == "" || strings.ContainsAny(token, " \t\r\n") {
		return "", fmt.Errorf("%w: malformed bearer token", domain.ErrTokenInvalid)
	}
	return token, nil
}
