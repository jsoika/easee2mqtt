package bridge

import (
	"fmt"
	"time"
)

// FreshnessRequest is what the two staleness checks decide on.
type FreshnessRequest struct {
	Now time.Time

	// StreamConnected and LastStreamMessage are the fast signal: the cloud
	// stream either dropped, or has gone quiet for longer than StaleAfter.
	StreamConnected   bool
	LastStreamMessage time.Time
	StaleAfter        time.Duration

	// LatestPulse and OfflineDelay are the slow signal: the charger's own sign
	// of life, which it sends at its leisure.
	LatestPulse  time.Time
	OfflineDelay time.Duration
}

// FreshnessVerdict says whether the published state may still be trusted.
type FreshnessVerdict struct {
	// StreamStale: the bridge is not hearing from the cloud.
	StreamStale bool
	// ChargerOffline: the cloud is fine, but the charger itself has gone quiet.
	ChargerOffline bool
	// Update is what to publish. Empty when everything is fresh — a healthy
	// state is not re-asserted here, the observations do that.
	Update State
	// Reason explains the verdict for the log.
	Reason string
}

// Stale reports whether either signal fired.
func (v FreshnessVerdict) Stale() bool {
	return v.StreamStale || v.ChargerOffline
}

// AssessFreshness decides whether the state on the topics is still true.
//
// Two separate signals on purpose, and they are not interchangeable:
//
//   - The stream is the fast one. If the websocket is down or has said nothing
//     for StaleAfter, the bridge has no idea what the charger is doing. That has
//     to be visible within minutes, because a controller regulating on data that
//     old is regulating on fiction.
//
//   - The charger's own pulse is the slow one. It arrives at the charger's
//     leisure, which is why the ported threshold is a full 17 minutes
//     (easee_hass, controller.py: check_latest_pulse / OFFLINE_DELAY). Shortening
//     it produces false alarms on a charger that is working perfectly well.
//
// Collapsing the two into one timeout means picking between false alarms and
// slow detection; keeping them apart gives both.
//
// A zero LatestPulse means the charger has not been read yet, which is not the
// same as offline and does not trigger the slow signal.
func AssessFreshness(request FreshnessRequest) FreshnessVerdict {
	var verdict FreshnessVerdict

	switch {
	case !request.StreamConnected:
		verdict.StreamStale = true
		verdict.Reason = "the cloud stream is not connected"
	case request.StaleAfter > 0 && !request.LastStreamMessage.IsZero() &&
		request.Now.Sub(request.LastStreamMessage) > request.StaleAfter:
		verdict.StreamStale = true
		verdict.Reason = fmt.Sprintf("the cloud stream has been silent for %s, longer than the %s limit",
			request.Now.Sub(request.LastStreamMessage).Truncate(time.Second), request.StaleAfter)
	}

	if request.OfflineDelay > 0 && !request.LatestPulse.IsZero() &&
		request.Now.Sub(request.LatestPulse) > request.OfflineDelay {
		verdict.ChargerOffline = true
		pulseReason := fmt.Sprintf("the charger last pulsed %s ago, longer than the %s limit",
			request.Now.Sub(request.LatestPulse).Truncate(time.Second), request.OfflineDelay)
		if verdict.Reason == "" {
			verdict.Reason = pulseReason
		} else {
			verdict.Reason += "; " + pulseReason
		}
	}

	if !verdict.Stale() {
		return verdict
	}

	// Both signals mean the same thing to a controller: this charger cannot be
	// regulated right now, so both publish the same offline state. The current
	// limit is deliberately left alone — it is what gets re-applied once the
	// charger is back, without the controller having to write it again.
	verdict.Update = OfflineState().WithUpdatedAt(request.Now)

	return verdict
}
