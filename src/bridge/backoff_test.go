package bridge

import (
	"testing"
	"time"
)

// TestStreamBackoff pins the values ported from pyeasee: immediate first retry,
// +30 s per further failure, capped at 300 s.
func TestStreamBackoff(t *testing.T) {
	tests := []struct {
		failures int
		want     time.Duration
	}{
		{failures: 0, want: 0},
		{failures: 1, want: 30 * time.Second},
		{failures: 2, want: 60 * time.Second},
		{failures: 5, want: 150 * time.Second},
		{failures: 10, want: 300 * time.Second},
		{failures: 11, want: 300 * time.Second},
		{failures: 1000, want: 300 * time.Second},
	}

	for _, tc := range tests {
		if got := StreamBackoff(tc.failures); got != tc.want {
			t.Errorf("StreamBackoff(%d) = %s, want %s", tc.failures, got, tc.want)
		}
	}
}

// TestStreamBackoffFirstAttemptIsImmediate: most disconnects are a dropped
// websocket that comes back at once. Waiting on the first attempt would turn
// every hiccup into a visible outage.
func TestStreamBackoffFirstAttemptIsImmediate(t *testing.T) {
	if got := StreamBackoff(0); got != 0 {
		t.Errorf("StreamBackoff(0) = %s, want no wait", got)
	}
}

// TestStreamBackoffNeverNegative guards the reset path: a counter that has been
// zeroed, or an unexpected negative, must not produce a negative timer.
func TestStreamBackoffNeverNegative(t *testing.T) {
	for _, failures := range []int{-1, -100} {
		if got := StreamBackoff(failures); got < 0 {
			t.Errorf("StreamBackoff(%d) = %s, want >= 0", failures, got)
		}
	}
}

// TestStreamBackoffIsMonotonic: a longer outage must never wait less than a
// shorter one.
func TestStreamBackoffIsMonotonic(t *testing.T) {
	previous := StreamBackoff(0)
	for failures := 1; failures <= 20; failures++ {
		current := StreamBackoff(failures)
		if current < previous {
			t.Fatalf("StreamBackoff(%d) = %s is shorter than StreamBackoff(%d) = %s",
				failures, current, failures-1, previous)
		}
		previous = current
	}
	if previous != StreamBackoffMax {
		t.Errorf("the backoff settled at %s, want the documented cap %s", previous, StreamBackoffMax)
	}
}
