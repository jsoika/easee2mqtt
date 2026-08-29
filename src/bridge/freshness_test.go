package bridge

import (
	"strings"
	"testing"
	"time"
)

func freshRequest(now time.Time) FreshnessRequest {
	return FreshnessRequest{
		Now:               now,
		StreamConnected:   true,
		LastStreamMessage: now.Add(-10 * time.Second),
		StaleAfter:        5 * time.Minute,
		LatestPulse:       now.Add(-time.Minute),
		OfflineDelay:      17 * time.Minute,
	}
}

func TestAssessFreshnessHealthy(t *testing.T) {
	now := time.Date(2026, 7, 29, 12, 0, 0, 0, time.UTC)

	verdict := AssessFreshness(freshRequest(now))

	if verdict.Stale() {
		t.Errorf("a healthy stream and a recent pulse were judged stale: %s", verdict.Reason)
	}
	if len(verdict.Update.Payloads()) != 0 {
		t.Errorf("a healthy state published %v, want nothing", verdict.Update.Payloads())
	}
}

// TestAssessFreshnessStreamIsTheFastSignal: a dropped or silent stream has to be
// visible within minutes, because a controller regulating on data that old is
// regulating on fiction.
func TestAssessFreshnessStreamIsTheFastSignal(t *testing.T) {
	now := time.Date(2026, 7, 29, 12, 0, 0, 0, time.UTC)

	t.Run("disconnected", func(t *testing.T) {
		request := freshRequest(now)
		request.StreamConnected = false

		verdict := AssessFreshness(request)
		if !verdict.StreamStale {
			t.Error("a disconnected stream was not judged stale")
		}
		if verdict.ChargerOffline {
			t.Error("a disconnected stream was reported as an offline charger")
		}
		if !strings.Contains(verdict.Reason, "not connected") {
			t.Errorf("Reason = %q, want it to say the stream is not connected", verdict.Reason)
		}
	})

	t.Run("silent for longer than the limit", func(t *testing.T) {
		request := freshRequest(now)
		request.LastStreamMessage = now.Add(-6 * time.Minute)

		verdict := AssessFreshness(request)
		if !verdict.StreamStale {
			t.Error("a stream silent for 6 minutes was not judged stale")
		}
	})

	t.Run("silence within the limit is fine", func(t *testing.T) {
		request := freshRequest(now)
		request.LastStreamMessage = now.Add(-4 * time.Minute)

		if AssessFreshness(request).Stale() {
			t.Error("4 minutes of silence with a 5 minute limit was judged stale")
		}
	})
}

// TestAssessFreshnessPulseIsTheSlowSignal pins the 17 minutes from
// easee_hass: OFFLINE_DELAY. The charger pulses slowly, so a shorter threshold
// produces false alarms on a charger that is working perfectly well.
func TestAssessFreshnessPulseIsTheSlowSignal(t *testing.T) {
	now := time.Date(2026, 7, 29, 12, 0, 0, 0, time.UTC)

	t.Run("a 16 minute old pulse is still fine", func(t *testing.T) {
		request := freshRequest(now)
		request.LatestPulse = now.Add(-16 * time.Minute)

		if AssessFreshness(request).ChargerOffline {
			t.Error("a 16 minute old pulse was judged offline, the documented limit is 17 minutes")
		}
	})

	t.Run("an 18 minute old pulse is offline", func(t *testing.T) {
		request := freshRequest(now)
		request.LatestPulse = now.Add(-18 * time.Minute)

		verdict := AssessFreshness(request)
		if !verdict.ChargerOffline {
			t.Error("an 18 minute old pulse was not judged offline")
		}
		if verdict.StreamStale {
			t.Error("an offline charger was reported as a dead stream — the two must stay apart")
		}
	})
}

// TestAssessFreshnessUnknownPulseIsNotOffline: before the first REST read there
// is no pulse, which is not the same as a charger that has gone quiet.
func TestAssessFreshnessUnknownPulseIsNotOffline(t *testing.T) {
	now := time.Date(2026, 7, 29, 12, 0, 0, 0, time.UTC)
	request := freshRequest(now)
	request.LatestPulse = time.Time{}

	if AssessFreshness(request).ChargerOffline {
		t.Error("a charger that has not been read yet was judged offline")
	}
}

// TestAssessFreshnessBothSignalsAreNamed: when both fire, the log has to say so,
// otherwise an operator fixes the network and wonders why nothing changed.
func TestAssessFreshnessBothSignalsAreNamed(t *testing.T) {
	now := time.Date(2026, 7, 29, 12, 0, 0, 0, time.UTC)
	request := freshRequest(now)
	request.StreamConnected = false
	request.LatestPulse = now.Add(-30 * time.Minute)

	verdict := AssessFreshness(request)
	if !verdict.StreamStale || !verdict.ChargerOffline {
		t.Fatalf("StreamStale = %t, ChargerOffline = %t, want both", verdict.StreamStale, verdict.ChargerOffline)
	}
	if !strings.Contains(verdict.Reason, "stream") || !strings.Contains(verdict.Reason, "pulse") {
		t.Errorf("Reason = %q, want both signals named", verdict.Reason)
	}
}

// TestAssessFreshnessPublishesTheOfflineState: whichever signal fired, what a
// controller sees is the same — F, not charging, no power — and the remembered
// current limit survives so it can be re-applied without a new command.
func TestAssessFreshnessPublishesTheOfflineState(t *testing.T) {
	now := time.Date(2026, 7, 29, 12, 0, 0, 0, time.UTC)
	request := freshRequest(now)
	request.StreamConnected = false

	update := AssessFreshness(request).Update

	if update.Status == nil || *update.Status != StatusError {
		t.Errorf("Status = %v, want F", update.Status)
	}
	if update.Enabled == nil || *update.Enabled {
		t.Errorf("Enabled = %v, want false", update.Enabled)
	}
	if update.PowerW == nil || *update.PowerW != 0 {
		t.Errorf("PowerW = %v, want 0", update.PowerW)
	}
	if update.Available == nil || *update.Available {
		t.Errorf("Available = %v, want false", update.Available)
	}
	if update.MaxCurrentA != nil {
		t.Error("the offline state overwrote the remembered current limit")
	}
	if !update.UpdatedAt.Equal(now) {
		t.Errorf("UpdatedAt = %s, want %s", update.UpdatedAt, now)
	}
}

// TestAssessFreshnessSwitchedOffChecks: a zero threshold switches a check off
// rather than making everything stale immediately.
func TestAssessFreshnessSwitchedOffChecks(t *testing.T) {
	now := time.Date(2026, 7, 29, 12, 0, 0, 0, time.UTC)
	request := freshRequest(now)
	request.StaleAfter = 0
	request.OfflineDelay = 0
	request.LastStreamMessage = now.Add(-24 * time.Hour)
	request.LatestPulse = now.Add(-24 * time.Hour)

	if AssessFreshness(request).Stale() {
		t.Error("zero thresholds made a connected stream stale")
	}
}
