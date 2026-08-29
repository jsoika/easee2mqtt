package bridge

import (
	"fmt"
	"time"
)

// Rate limits of the Easee cloud API, ported from nordicopen/pyeasee
// (throttler.py and easee.py). They are the values that project has been running
// against the production API for years, and they are stricter than the "20
// requests per minute" the public documentation mentions — which is why they are
// used instead.
const (
	// GeneralRequestLimit / GeneralRequestWindow apply to the API as a whole.
	GeneralRequestLimit  = 500
	GeneralRequestWindow = 300 * time.Second
	// SiteRequestLimit / SiteRequestWindow apply to the site endpoints only.
	// They are an order of magnitude stricter, so they need their own budget:
	// sharing one with the general traffic would let a solar controller spend
	// the site budget within minutes.
	SiteRequestLimit  = 10
	SiteRequestWindow = time.Hour
)

// RateWindow is a sliding window rate limiter. It answers "may I send a request
// right now, and if not, for how long must I wait".
//
// Sliding rather than fixed windows: a fixed window lets a caller spend the
// whole budget at the very end of one window and again at the start of the next,
// which is exactly the burst the limit is meant to prevent.
//
// It is not safe for concurrent use; callers hold their own lock. Time is passed
// in rather than read from the clock, so the behaviour can be tested without
// waiting for real minutes to pass.
type RateWindow struct {
	limit  int
	window time.Duration
	// sent holds the timestamps of the requests still inside the window, oldest
	// first.
	sent []time.Time
	// blockedUntil is a hold the server itself asked for, via the retry-after
	// header of a 429. It overrides the computed budget: the server knows when
	// it will serve us again, and guessing earlier only extends the lockout.
	blockedUntil time.Time
}

// NewRateWindow builds a limiter of limit requests per window.
func NewRateWindow(limit int, window time.Duration) (*RateWindow, error) {
	if limit < 1 {
		return nil, fmt.Errorf("rate window: limit %d must be >= 1", limit)
	}
	if window <= 0 {
		return nil, fmt.Errorf("rate window: window %s must be > 0", window)
	}
	return &RateWindow{limit: limit, window: window, sent: make([]time.Time, 0, limit)}, nil
}

// Reserve records a request sent at now and reports that it may go out. When the
// budget is spent it records nothing and returns how long the caller has to wait
// for the oldest request to leave the window.
func (w *RateWindow) Reserve(now time.Time) (time.Duration, bool) {
	if now.Before(w.blockedUntil) {
		return w.blockedUntil.Sub(now), false
	}
	w.expire(now)

	if len(w.sent) < w.limit {
		w.sent = append(w.sent, now)
		return 0, true
	}

	// The oldest request in the window is the one whose expiry frees a slot.
	wait := w.sent[0].Add(w.window).Sub(now)
	if wait < 0 {
		wait = 0
	}
	return wait, false
}

// Block holds every request back until the given time, on top of whatever the
// budget itself allows. It is how the retry-after of a 429 is honoured. An
// earlier time than one already set is ignored, so a stale answer cannot lift a
// longer hold.
func (w *RateWindow) Block(until time.Time) {
	if until.After(w.blockedUntil) {
		w.blockedUntil = until
	}
}

// Remaining is how many requests the budget still allows at now. A hold from
// Block leaves nothing available, whatever the window says.
func (w *RateWindow) Remaining(now time.Time) int {
	if now.Before(w.blockedUntil) {
		return 0
	}
	w.expire(now)
	return w.limit - len(w.sent)
}

// expire drops the requests that have left the window.
func (w *RateWindow) expire(now time.Time) {
	cutoff := now.Add(-w.window)
	drop := 0
	for drop < len(w.sent) && !w.sent[drop].After(cutoff) {
		drop++
	}
	if drop > 0 {
		w.sent = append(w.sent[:0], w.sent[drop:]...)
	}
}
