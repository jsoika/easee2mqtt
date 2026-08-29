package bridge

import "time"

// Reconnect backoff of the Easee stream, ported from nordicopen/pyeasee,
// easee.py: SR_MIN_BACKOFF / SR_INC_BACKOFF / SR_MAX_BACKOFF.
//
// The first attempt is immediate: most disconnects are a dropped websocket that
// reconnects at once, and making every one of them wait half a minute would turn
// a hiccup into a visible outage. From then on it grows linearly rather than
// exponentially, which keeps the worst case at five minutes instead of hours.
const (
	StreamBackoffMin  = 0
	StreamBackoffStep = 30 * time.Second
	StreamBackoffMax  = 300 * time.Second
)

// StreamBackoff is how long to wait before a reconnect attempt, given how many
// attempts have already failed in a row. A successful connect resets the counter
// to zero, which is what makes the first retry after a good period immediate
// again.
func StreamBackoff(consecutiveFailures int) time.Duration {
	if consecutiveFailures <= 0 {
		return StreamBackoffMin
	}

	wait := StreamBackoffMin + time.Duration(consecutiveFailures)*StreamBackoffStep
	if wait > StreamBackoffMax {
		return StreamBackoffMax
	}
	return wait
}
