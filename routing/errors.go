package routing

import (
	"errors"
	"time"
)

// Kind is the stable reason of a failed call. Every interface reports the same one.
type Kind string

// Values of Kind.
const (
	KindInvalidRequest        Kind = "invalid_request"
	KindSelectionConflict     Kind = "selection_conflict"
	KindChoiceExpired         Kind = "choice_expired"
	KindUnauthenticated       Kind = "unauthenticated"
	KindForbidden             Kind = "forbidden"
	KindNotFound              Kind = "not_found"
	KindRateLimited           Kind = "rate_limited"
	KindNoEligibleRoute       Kind = "no_eligible_route"
	KindUnsupportedCapability Kind = "unsupported_capability"
	KindUnsupportedEffort     Kind = "unsupported_effort"
	KindModelUnavailable      Kind = "model_unavailable"
	KindLoginUnavailable      Kind = "login_unavailable"
	KindConflict              Kind = "conflict"
	KindAttemptsExhausted     Kind = "attempts_exhausted"
	KindQuotaExhausted        Kind = "quota_exhausted"
	KindBusy                  Kind = "busy"
	KindCatalogUnavailable    Kind = "catalog_unavailable"
	KindSummaryUnavailable    Kind = "summary_unavailable"
	KindTransferRefused       Kind = "transfer_refused"
	KindAuthFailed            Kind = "auth_failed"
	KindCLIFailed             Kind = "cli_failed"
	KindOutputLimit           Kind = "output_limit"
	KindTimeout               Kind = "timeout"
	KindCancelled             Kind = "cancelled"
	KindInterrupted           Kind = "interrupted"
	KindInternal              Kind = "internal"
)

// Kinds returns every Kind.
func Kinds() []Kind {
	return []Kind{
		KindInvalidRequest, KindSelectionConflict, KindChoiceExpired, KindUnauthenticated, KindForbidden, KindNotFound,
		KindRateLimited, KindNoEligibleRoute, KindUnsupportedCapability, KindUnsupportedEffort, KindModelUnavailable,
		KindLoginUnavailable, KindConflict, KindAttemptsExhausted, KindQuotaExhausted, KindBusy, KindCatalogUnavailable,
		KindSummaryUnavailable, KindTransferRefused, KindAuthFailed, KindCLIFailed, KindOutputLimit, KindTimeout,
		KindCancelled, KindInterrupted, KindInternal,
	}
}

// Error is a failed call. Kind and Detail are safe to show to the caller; Err is for the host's logs.
type Error struct {
	Kind Kind
	// Detail is a fixed sentence: never CLI output, a prompt or an account.
	Detail string
	// RetryAfter is when trying again may help; zero when nobody said.
	RetryAfter time.Time
	Err        error
}

func (e *Error) Error() string {
	s := "aicli: " + string(e.Kind)
	if e.Detail != "" {
		s += ": " + e.Detail
	}
	if e.Err != nil {
		s += ": " + e.Err.Error()
	}
	return s
}

func (e *Error) Unwrap() error { return e.Err }

// Fail returns an *Error.
func Fail(kind Kind, detail string) *Error { return &Error{Kind: kind, Detail: detail} }

// KindOf returns err's Kind: "" for nil and KindInternal for an error without one.
func KindOf(err error) Kind {
	if err == nil {
		return ""
	}
	var e *Error
	if errors.As(err, &e) {
		return e.Kind
	}
	return KindInternal
}
