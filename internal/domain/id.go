package domain

import (
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

// UTCLayout is the canonical microsecond-precision RFC 3339 UTC timestamp format
// used across SQLite, REST API, and MCP contracts.
const UTCLayout = "2006-01-02T15:04:05.000000Z"

// NewID generates a monotonically ordered RFC 9562 UUIDv7 string in lowercase
// canonical hyphenated form.
func NewID() (string, error) {
	u, err := uuid.NewV7()
	if err != nil {
		return "", fmt.Errorf("domain: generate uuidv7: %w", err)
	}
	return u.String(), nil
}

// MustNewID generates a UUIDv7 string and panics if the CSPRNG fails.
func MustNewID() string {
	id, err := NewID()
	if err != nil {
		panic(err)
	}
	return id
}

// ValidateUUIDv7 reports whether s is a valid lowercase hyphenated RFC 9562 UUIDv7.
func ValidateUUIDv7(s string) bool {
	if len(s) != 36 {
		return false
	}
	u, err := uuid.Parse(s)
	if err != nil {
		return false
	}
	return u.String() == s && u.Version() == uuid.Version(7) && u.Variant() == uuid.RFC4122
}

// NowUTC returns the current UTC timestamp formatted with UTCLayout.
func NowUTC() string {
	return time.Now().UTC().Format(UTCLayout)
}

// FormatUTC formats t in UTC using UTCLayout.
func FormatUTC(t time.Time) string {
	return t.UTC().Format(UTCLayout)
}

// ParseUTC parses an ISO-8601 / RFC 3339 UTC timestamp ending with 'Z'.
func ParseUTC(s string) (time.Time, error) {
	if len(s) < 20 || s[10] != 'T' || !strings.HasSuffix(s, "Z") {
		return time.Time{}, fmt.Errorf("%w: timestamp %q must be UTC RFC3339 ending in Z", ErrInvalidInput, s)
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}, fmt.Errorf("%w: invalid UTC timestamp %q: %v", ErrInvalidInput, s, err)
	}
	return t.UTC(), nil
}

// ValidateJJChangeID reports whether id is a valid 32-character lowercase
// Jujutsu reverse-hex Change ID (characters 'k' through 'z').
func ValidateJJChangeID(id string) bool {
	if len(id) != 32 {
		return false
	}
	for i := 0; i < len(id); i++ {
		if id[i] < 'k' || id[i] > 'z' {
			return false
		}
	}
	return true
}
