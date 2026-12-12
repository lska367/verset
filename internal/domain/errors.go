package domain

import "errors"

var (
	ErrNotFound              = errors.New("domain: not found")
	ErrConflict              = errors.New("domain: conflict")
	ErrInvalidTransition     = errors.New("domain: invalid state transition")
	ErrForbidden             = errors.New("domain: forbidden")
	ErrSelfApprovalForbidden = errors.New("domain: self-approval or same-agent review is forbidden")
	ErrTaintedForbidden      = errors.New("domain: operation blocked due to tainted session")
	ErrPathDenied            = errors.New("domain: path is outside allowed write globs or matches deny globs")
	ErrTokenInvalid          = errors.New("domain: token is invalid")
	ErrTokenExpired          = errors.New("domain: token has expired")
	ErrTokenRevoked          = errors.New("domain: token has been revoked")
	ErrBudgetExceeded        = errors.New("domain: token budget exceeded")
	ErrInvalidInput          = errors.New("domain: invalid input")
)
