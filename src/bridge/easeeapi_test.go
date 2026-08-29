package bridge

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// TestDescribeAPIError pins the mapping from pyeasee's raise_for_status: an
// operator reading the log has to be able to tell a wrong configuration from a
// locked out account from a bad day in the cloud.
func TestDescribeAPIError(t *testing.T) {
	now := time.Date(2026, 7, 29, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		statusCode    int
		wantKind      APIErrorKind
		wantReauth    bool
		wantRetryable bool
	}{
		{statusCode: 400, wantKind: APIErrorBadRequest},
		{statusCode: 401, wantKind: APIErrorUnauthorized, wantReauth: true},
		{statusCode: 403, wantKind: APIErrorForbidden},
		{statusCode: 404, wantKind: APIErrorNotFound},
		{statusCode: 429, wantKind: APIErrorRateLimited, wantRetryable: true},
		{statusCode: 500, wantKind: APIErrorServer, wantRetryable: true},
		{statusCode: 503, wantKind: APIErrorServer, wantRetryable: true},
		{statusCode: 418, wantKind: APIErrorOther},
	}

	for _, tc := range tests {
		t.Run(fmt.Sprint(tc.statusCode), func(t *testing.T) {
			got := DescribeAPIError(tc.statusCode, "", now)

			if got.Kind != tc.wantKind {
				t.Errorf("Kind = %q, want %q", got.Kind, tc.wantKind)
			}
			if got.StatusCode != tc.statusCode {
				t.Errorf("StatusCode = %d, want %d", got.StatusCode, tc.statusCode)
			}
			if got.NeedsReauth() != tc.wantReauth {
				t.Errorf("NeedsReauth() = %t, want %t", got.NeedsReauth(), tc.wantReauth)
			}
			if got.Retryable() != tc.wantRetryable {
				t.Errorf("Retryable() = %t, want %t", got.Retryable(), tc.wantRetryable)
			}
			if got.Message == "" {
				t.Error("Message is empty, a bare status code is what this mapping exists to avoid")
			}
			if !strings.Contains(got.Error(), fmt.Sprint(tc.statusCode)) {
				t.Errorf("Error() = %q, want the status code in it", got.Error())
			}
		})
	}
}

// TestAPIErrorIsUnwrappable: callers decide on the kind after the error has been
// wrapped with the endpoint it came from.
func TestAPIErrorIsUnwrappable(t *testing.T) {
	wrapped := fmt.Errorf("GET /api/chargers: %w", DescribeAPIError(401, "", time.Now()))

	var apiErr *APIError
	if !errors.As(wrapped, &apiErr) {
		t.Fatal("errors.As could not recover the APIError from a wrapped chain")
	}
	if !apiErr.NeedsReauth() {
		t.Error("the recovered error does not ask for a re-authentication")
	}
}

// TestAPIErrorTextIsFullyDetermined: the login and refresh endpoints answer with
// tokens in the body, so nothing an error prints may come from the response.
// Every part of the text has to be derivable from the status code and the
// retry-after alone — which is what this checks, by rebuilding it.
func TestAPIErrorTextIsFullyDetermined(t *testing.T) {
	now := time.Date(2026, 7, 29, 12, 0, 0, 0, time.UTC)

	for _, statusCode := range []int{400, 401, 403, 404, 429, 500, 418} {
		err := DescribeAPIError(statusCode, "30", now)

		want := fmt.Sprintf("easee api: %s (HTTP %d), retry after %s", err.Message, statusCode, err.RetryAfter)
		if err.Error() != want {
			t.Errorf("Error() = %q, want %q", err.Error(), want)
		}
		if !strings.HasPrefix(err.Message, "bad request") &&
			!strings.HasPrefix(err.Message, "unauthorized") &&
			!strings.HasPrefix(err.Message, "forbidden") &&
			!strings.HasPrefix(err.Message, "not found") &&
			!strings.HasPrefix(err.Message, "too many requests") &&
			!strings.HasPrefix(err.Message, "server failure") &&
			!strings.HasPrefix(err.Message, "unexpected response") {
			t.Errorf("Message = %q, which is not one of the fixed texts", err.Message)
		}
	}
}

func TestParseRetryAfter(t *testing.T) {
	now := time.Date(2026, 7, 29, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		name   string
		raw    string
		want   time.Duration
		wantOK bool
	}{
		{name: "seconds", raw: "120", want: 2 * time.Minute, wantOK: true},
		{name: "fractional seconds", raw: "1.5", want: 1500 * time.Millisecond, wantOK: true},
		{name: "http date in the future", raw: "Wed, 29 Jul 2026 12:05:00 GMT", want: 5 * time.Minute, wantOK: true},
		{name: "http date in the past", raw: "Wed, 29 Jul 2026 11:55:00 GMT"},
		{name: "zero seconds", raw: "0"},
		{name: "negative seconds", raw: "-5"},
		{name: "empty", raw: ""},
		{name: "nonsense", raw: "soon"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := ParseRetryAfter(tc.raw, now)
			if ok != tc.wantOK {
				t.Fatalf("ParseRetryAfter(%q) ok = %t, want %t", tc.raw, ok, tc.wantOK)
			}
			if ok && got != tc.want {
				t.Errorf("ParseRetryAfter(%q) = %s, want %s", tc.raw, got, tc.want)
			}
		})
	}
}

// TestDescribeAPIErrorUsesRetryAfter: honouring the header is what keeps a 429
// from turning into a longer lockout than the server intended.
func TestDescribeAPIErrorUsesRetryAfter(t *testing.T) {
	now := time.Date(2026, 7, 29, 12, 0, 0, 0, time.UTC)

	err := DescribeAPIError(429, "60", now)
	if err.RetryAfter != time.Minute {
		t.Errorf("RetryAfter = %s, want 1m", err.RetryAfter)
	}
	if !strings.Contains(err.Error(), "1m") {
		t.Errorf("Error() = %q, want the wait in it", err.Error())
	}

	// A missing header must not invent one; the caller falls back on its own
	// backoff rather than on a guess.
	if got := DescribeAPIError(429, "", now); got.RetryAfter != 0 {
		t.Errorf("RetryAfter without a header = %s, want 0", got.RetryAfter)
	}
}
