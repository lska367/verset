package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/lska367/verset/internal/auth"
	"github.com/lska367/verset/internal/domain"
	"github.com/lska367/verset/internal/events"
	"github.com/lska367/verset/internal/vcs/jjengine"
	"github.com/lska367/verset/internal/vcs/mirror"
)

const (
	defaultMaxJSONBodyBytes int64 = 4 << 20 // 4 MiB cap for standard control-plane requests
	maxTelemetryBodyBytes   int64 = 16 << 20
)

// ProblemDetail implements RFC 9457 application/problem+json responses.
type ProblemDetail struct {
	Type         string `json:"type"`
	Title        string `json:"title"`
	Status       int    `json:"status"`
	Code         string `json:"code"`
	Detail       string `json:"detail"`
	RequestID    string `json:"request_id"`
	Timestamp    string `json:"timestamp"`
	AuditEventID string `json:"audit_event_id,omitempty"`
}

// PageResponse represents the standardized cursor-paginated list envelope.
type PageResponse[T any] struct {
	Items      []T     `json:"items"`
	NextCursor *string `json:"next_cursor"`
}

func newPageResponse[T any](items []T, nextCursor string) PageResponse[T] {
	if items == nil {
		items = []T{}
	}
	var next *string
	if strings.TrimSpace(nextCursor) != "" {
		c := strings.TrimSpace(nextCursor)
		next = &c
	}
	return PageResponse[T]{
		Items:      items,
		NextCursor: next,
	}
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeProblem(w http.ResponseWriter, r *http.Request, status int, code, detail string, auditEventID ...string) {
	prob := ProblemDetail{
		Type:      "https://verset.dev/problems/" + strings.ToLower(strings.ReplaceAll(code, "_", "-")),
		Title:     http.StatusText(status),
		Status:    status,
		Code:      code,
		Detail:    detail,
		RequestID: auth.RequestIDFromContext(r.Context()),
		Timestamp: domain.NowUTC(),
	}
	if len(auditEventID) > 0 && strings.TrimSpace(auditEventID[0]) != "" {
		prob.AuditEventID = strings.TrimSpace(auditEventID[0])
	}
	w.Header().Set("Content-Type", "application/problem+json")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(prob)
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any, maxBytes int64) error {
	if maxBytes <= 0 {
		maxBytes = defaultMaxJSONBodyBytes
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil {
		if errors.Is(err, io.EOF) {
			return fmt.Errorf("%w: empty request body", domain.ErrInvalidInput)
		}
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return fmt.Errorf("%w: request body exceeds maximum size", domain.ErrInvalidInput)
		}
		return fmt.Errorf("%w: malformed JSON body: %v", domain.ErrInvalidInput, err)
	}
	// Reject trailing garbage beyond a single top-level JSON value.
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return fmt.Errorf("%w: trailing content after JSON body", domain.ErrInvalidInput)
	}
	return nil
}

func decodeOptionalJSON(w http.ResponseWriter, r *http.Request, dst any, maxBytes int64) error {
	if r.Body == nil || r.ContentLength == 0 {
		return nil
	}
	if maxBytes <= 0 {
		maxBytes = defaultMaxJSONBodyBytes
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return fmt.Errorf("%w: request body exceeds maximum size", domain.ErrInvalidInput)
		}
		return fmt.Errorf("%w: read request body: %v", domain.ErrInvalidInput, err)
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return nil
	}
	if err := json.Unmarshal([]byte(trimmed), dst); err != nil {
		return fmt.Errorf("%w: malformed JSON body: %v", domain.ErrInvalidInput, err)
	}
	return nil
}

func mapAndWriteError(w http.ResponseWriter, r *http.Request, err error) {
	if err == nil {
		return
	}
	msg := err.Error()
	lower := strings.ToLower(msg)

	switch {
	case errors.Is(err, domain.ErrTokenInvalid),
		errors.Is(err, domain.ErrTokenExpired),
		errors.Is(err, domain.ErrTokenRevoked):
		writeProblem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", msg)
	case errors.Is(err, auth.ErrCSRFInvalid):
		writeProblem(w, r, http.StatusForbidden, "CSRF_TOKEN_INVALID", msg)
	case errors.Is(err, domain.ErrTaintedForbidden):
		writeProblem(w, r, http.StatusForbidden, "POLICY_TAINT_BLOCKED", msg)
	case errors.Is(err, domain.ErrPathDenied):
		writeProblem(w, r, http.StatusForbidden, "PATH_SCOPE_DENIED", msg)
	case errors.Is(err, domain.ErrSelfApprovalForbidden):
		writeProblem(w, r, http.StatusForbidden, "FORBIDDEN_SELF_APPROVAL", msg)
	case errors.Is(err, mirror.ErrMirrorPushDisabled):
		writeProblem(w, r, http.StatusForbidden, "MIRROR_PUSH_DISABLED", msg)
	case errors.Is(err, jjengine.ErrBranchProtected),
		errors.Is(err, jjengine.ErrSymlinkEscape):
		writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", msg)
	case errors.Is(err, domain.ErrForbidden):
		if strings.Contains(lower, "human-only") || strings.Contains(lower, "human only") {
			writeProblem(w, r, http.StatusForbidden, "FORBIDDEN_HUMAN_ONLY", msg)
			return
		}
		if strings.Contains(lower, "cannot access repo") || strings.Contains(lower, "cross-repo") || strings.Contains(lower, "bound to repo") {
			writeProblem(w, r, http.StatusForbidden, "FORBIDDEN_CROSS_REPO", msg)
			return
		}
		writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", msg)
	case errors.Is(err, domain.ErrBudgetExceeded),
		errors.Is(err, domain.ErrQuotaCostExceeded),
		errors.Is(err, domain.ErrQuotaSandboxExceeded):
		writeProblem(w, r, http.StatusTooManyRequests, "QUOTA_EXCEEDED", msg)
	case errors.Is(err, domain.ErrNotFound):
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", msg)
	case errors.Is(err, domain.ErrReleaseImmutable):
		writeProblem(w, r, http.StatusConflict, "RELEASE_IMMUTABLE", msg)
	case errors.Is(err, domain.ErrCodeOwnerRequired):
		writeProblem(w, r, http.StatusConflict, "CODEOWNER_APPROVAL_REQUIRED", msg)
	case errors.Is(err, domain.ErrAttestationInvalid):
		writeProblem(w, r, http.StatusUnprocessableEntity, "ATTESTATION_INVALID", msg)
	case errors.Is(err, domain.ErrSecretDetected):
		writeProblem(w, r, http.StatusUnprocessableEntity, "SECRET_DETECTED", msg)
	case errors.Is(err, events.ErrSSRFBlocked):
		writeProblem(w, r, http.StatusBadRequest, "SSRF_BLOCKED", msg)
	case errors.Is(err, jjengine.ErrMergeGateFailed):
		writeProblem(w, r, http.StatusConflict, "MERGE_GATE_FAILED", msg)
	case errors.Is(err, jjengine.ErrRevisionConflict),
		errors.Is(err, jjengine.ErrMergeConflict),
		errors.Is(err, jjengine.ErrMirrorDiverged),
		errors.Is(err, jjengine.ErrPushLeaseNotFound),
		errors.Is(err, domain.ErrConflict):
		writeProblem(w, r, http.StatusConflict, "CONFLICT", msg)
	case errors.Is(err, domain.ErrInvalidTransition),
		errors.Is(err, mirror.ErrMirrorDisabled):
		writeProblem(w, r, http.StatusConflict, "INVALID_TRANSITION", msg)
	case errors.Is(err, jjengine.ErrLockTimeout):
		writeProblem(w, r, http.StatusServiceUnavailable, "LOCK_TIMEOUT", msg)
	case errors.Is(err, domain.ErrInvalidInput),
		errors.Is(err, mirror.ErrInvalidMirrorAuth),
		errors.Is(err, mirror.ErrMirrorProviderUnsupported):
		writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", msg)
	default:
		writeProblem(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "internal server error")
	}
}
