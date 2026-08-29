package bridge

import (
	"fmt"
	"net/http"
	"strconv"
	"time"
)

// APIErrorKind classifies what an Easee cloud API status code means for the
// bridge. The mapping is ported from
// nordicopen/pyeasee, easee.py: raise_for_status — a status code alone tells an
// operator nothing about whether their configuration is wrong, their account is
// locked out or the cloud is simply having a bad day.
type APIErrorKind string

const (
	// APIErrorBadRequest: the request itself is wrong. Retrying changes nothing.
	APIErrorBadRequest APIErrorKind = "bad_request"
	// APIErrorUnauthorized: the token is gone or expired, a re-authentication
	// is the only way forward.
	APIErrorUnauthorized APIErrorKind = "unauthorized"
	// APIErrorForbidden: authenticated, but not allowed to touch this charger.
	APIErrorForbidden APIErrorKind = "forbidden"
	// APIErrorNotFound: the charger or endpoint does not exist.
	APIErrorNotFound APIErrorKind = "not_found"
	// APIErrorRateLimited: the request budget is spent, see RetryAfter.
	APIErrorRateLimited APIErrorKind = "rate_limited"
	// APIErrorServer: the cloud failed, retrying later is reasonable.
	APIErrorServer APIErrorKind = "server_failure"
	// APIErrorOther: an unexpected status the bridge has no rule for.
	APIErrorOther APIErrorKind = "unexpected"
)

// APIError is a failed Easee cloud API call, in a form the log can print and
// the caller can decide on.
//
// It deliberately carries no response body: the login and refresh endpoints
// answer with tokens, and an error type that keeps bodies would sooner or later
// print one.
type APIError struct {
	StatusCode int
	Kind       APIErrorKind
	Message    string
	// RetryAfter is the wait the server asked for, from the retry-after header.
	// Zero means it did not ask.
	RetryAfter time.Duration
}

func (e *APIError) Error() string {
	if e.RetryAfter > 0 {
		return fmt.Sprintf("easee api: %s (HTTP %d), retry after %s", e.Message, e.StatusCode, e.RetryAfter)
	}
	return fmt.Sprintf("easee api: %s (HTTP %d)", e.Message, e.StatusCode)
}

// NeedsReauth reports whether this error is worth a token refresh or re-login.
func (e *APIError) NeedsReauth() bool {
	return e.Kind == APIErrorUnauthorized
}

// Retryable reports whether repeating the same call could succeed later.
func (e *APIError) Retryable() bool {
	return e.Kind == APIErrorRateLimited || e.Kind == APIErrorServer
}

// DescribeAPIError turns a status code and the retry-after header into the error
// the caller logs and acts on. now is passed in so the HTTP-date form of
// retry-after can be resolved without reading the clock here.
func DescribeAPIError(statusCode int, retryAfterHeader string, now time.Time) *APIError {
	err := &APIError{StatusCode: statusCode}
	if wait, ok := ParseRetryAfter(retryAfterHeader, now); ok {
		err.RetryAfter = wait
	}

	switch {
	case statusCode == http.StatusBadRequest:
		err.Kind = APIErrorBadRequest
		err.Message = "bad request, the cloud rejected the payload"
	case statusCode == http.StatusUnauthorized:
		err.Kind = APIErrorUnauthorized
		err.Message = "unauthorized, the access token is not valid any more"
	case statusCode == http.StatusForbidden:
		err.Kind = APIErrorForbidden
		err.Message = "forbidden, this account may not access that charger"
	case statusCode == http.StatusNotFound:
		err.Kind = APIErrorNotFound
		err.Message = "not found, check the charger id"
	case statusCode == http.StatusTooManyRequests:
		err.Kind = APIErrorRateLimited
		err.Message = "too many requests, the API rate limit is exhausted"
	case statusCode >= 500:
		err.Kind = APIErrorServer
		err.Message = "server failure in the Easee cloud"
	default:
		err.Kind = APIErrorOther
		err.Message = "unexpected response status"
	}
	return err
}

// ParseRetryAfter reads the retry-after header, which RFC 9110 allows in two
// forms: a number of seconds or an HTTP date.
//
// Honouring it matters: blindly retrying a 429 extends the lockout instead of
// ending it (nordicopen/pyeasee: TooManyRequestsException). A header that cannot
// be parsed, or one pointing into the past, yields false — the caller then falls
// back on its own backoff rather than on a guess taken from a broken header.
func ParseRetryAfter(raw string, now time.Time) (time.Duration, bool) {
	if raw == "" {
		return 0, false
	}

	if seconds, err := strconv.ParseFloat(raw, 64); err == nil {
		if seconds <= 0 {
			return 0, false
		}
		return time.Duration(seconds * float64(time.Second)), true
	}

	if at, err := http.ParseTime(raw); err == nil {
		wait := at.Sub(now)
		if wait <= 0 {
			return 0, false
		}
		return wait, true
	}

	return 0, false
}
