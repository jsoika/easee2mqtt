package bridge

import (
	"fmt"
	"math"
	"time"
)

// CurrentWriteAction is what should happen with a requested charging current.
type CurrentWriteAction string

const (
	// CurrentWriteNow: send the setpoint to the charger.
	CurrentWriteNow CurrentWriteAction = "write"
	// CurrentWriteSkip: the charger already has this value, near enough that
	// writing again would cost a request and change nothing.
	CurrentWriteSkip CurrentWriteAction = "skip"
	// CurrentWriteDefer: the value is new, but the last write was too recent.
	// The caller retries after Wait with whatever the setpoint is by then —
	// deliberately not with this one, see PlanCurrentWrite.
	CurrentWriteDefer CurrentWriteAction = "defer"
)

// CurrentWritePlan is the answer to "should this setpoint go to the charger now".
type CurrentWritePlan struct {
	Action CurrentWriteAction
	// AmpsA is the requested value after clamping. It is what to write for
	// CurrentWriteNow, and what the charger is assumed to hold for the others.
	AmpsA float64
	// Wait is how long until a deferred write may go out.
	Wait time.Duration
	// Reason explains the decision for the log.
	Reason string
	// Clamped marks that the requested value was outside the allowed range.
	Clamped bool
}

// CurrentWriteRequest is everything the decision needs. Time is passed in rather
// than read from the clock, so the whole coalescing behaviour is testable
// without waiting for real seconds to pass.
type CurrentWriteRequest struct {
	// DesiredA is what the controller asked for.
	DesiredA float64
	// MinA and MaxA are the configured bounds of the installation.
	MinA float64
	MaxA float64
	// ChargerMaxA is the ceiling the hardware reports (observation 47). Zero
	// means it has not been reported yet and only the configured bound applies.
	ChargerMaxA float64
	// LastWrittenA is the setpoint the charger was last given, valid only when
	// HaveLastWritten is set.
	LastWrittenA    float64
	HaveLastWritten bool
	LastWriteAt     time.Time
	Now             time.Time
	// MinInterval is the shortest gap between two writes.
	MinInterval time.Duration
	// StepA is the smallest change worth a write.
	StepA float64
	// Force writes even when the value is unchanged. It is how the setpoint TTL
	// is renewed: the charger drops the value when it expires, so the same
	// number has to be written again before that happens.
	Force bool
}

// PlanCurrentWrite decides whether a charging current setpoint reaches the
// charger now.
//
// Two things keep the API rate limit intact. A change smaller than StepA is not
// written at all — a vehicle cannot tell 15.8 A from 16 A, and a solar
// controller produces such changes by the minute. And two writes never happen
// closer together than MinInterval.
//
// What a deferred write must *not* do is queue the value: by the time the wait
// is over, a regulating controller has produced several newer setpoints, and
// replaying the old one would drive the charger to a value nobody wants any
// more. The caller therefore re-plans with the current setpoint when the wait
// expires; the intermediate values are dropped on purpose.
func PlanCurrentWrite(request CurrentWriteRequest) (CurrentWritePlan, error) {
	amps, clamped, err := ClampCurrent(request.DesiredA, request.MinA, request.MaxA, request.ChargerMaxA)
	if err != nil {
		return CurrentWritePlan{}, fmt.Errorf("current write: %w", err)
	}

	plan := CurrentWritePlan{AmpsA: amps, Clamped: clamped}

	if request.HaveLastWritten && !request.Force && math.Abs(amps-request.LastWrittenA) < request.StepA {
		plan.Action = CurrentWriteSkip
		plan.Reason = fmt.Sprintf("change from %g A to %g A is below the %g A threshold",
			request.LastWrittenA, amps, request.StepA)
		return plan, nil
	}

	if request.HaveLastWritten && request.MinInterval > 0 {
		if since := request.Now.Sub(request.LastWriteAt); since < request.MinInterval {
			plan.Action = CurrentWriteDefer
			plan.Wait = request.MinInterval - since
			plan.Reason = fmt.Sprintf("last write was %s ago, minimum interval is %s",
				since.Truncate(time.Millisecond), request.MinInterval)
			return plan, nil
		}
	}

	plan.Action = CurrentWriteNow
	plan.Reason = fmt.Sprintf("setpoint %g A", amps)
	if request.Force {
		plan.Reason += " (renewing the setpoint before it expires)"
	}
	return plan, nil
}

// MinStartCurrentA is the lowest current a session should be started with.
//
// Easee's firmware delays a session that starts at 6 A by roughly five minutes —
// the same quirk evcc works around in its own Easee charger ("Easee firmware
// delays ~5 min when starting at 6A"). Starting one ampere higher and regulating
// down afterwards costs nothing and saves the wait.
const MinStartCurrentA = 7

// StartCurrent is the current to set when a session is being started. It reports
// whether the workaround changed anything, so the log can say why the charger
// briefly draws more than the controller asked for.
//
// enabled comes from configuration: an installation whose firmware no longer has
// the quirk should be able to switch it off rather than live with an unexplained
// jump at every start.
func StartCurrent(desiredA float64, enabled bool) (amps float64, applied bool) {
	if !enabled || desiredA >= MinStartCurrentA {
		return desiredA, false
	}
	return MinStartCurrentA, true
}

// ClampCurrent limits a requested current to what the installation and the
// hardware allow, i.e. to [minA, min(maxA, chargerMaxA)].
//
// A chargerMaxA of zero means the charger has not reported its ceiling yet; only
// the configured bound applies then. Clamping rather than refusing is
// deliberate: a controller asking for more than the installation allows should
// charge at the maximum, not not at all.
func ClampCurrent(desiredA, minA, maxA, chargerMaxA float64) (amps float64, clamped bool, err error) {
	if math.IsNaN(desiredA) || math.IsInf(desiredA, 0) {
		return 0, false, fmt.Errorf("requested current %v is not a finite value", desiredA)
	}
	if minA <= 0 {
		return 0, false, fmt.Errorf("minimum current %g A must be > 0", minA)
	}
	if maxA < minA {
		return 0, false, fmt.Errorf("maximum current %g A is below the minimum %g A", maxA, minA)
	}

	ceiling := maxA
	if chargerMaxA > 0 && chargerMaxA < ceiling {
		ceiling = chargerMaxA
	}
	// A hardware ceiling below the configured minimum would leave an empty
	// range; the charger's own limit wins, because writing above it is refused.
	if ceiling < minA {
		return ceiling, desiredA != ceiling, nil
	}

	switch {
	case desiredA < minA:
		return minA, true, nil
	case desiredA > ceiling:
		return ceiling, true, nil
	default:
		return desiredA, false, nil
	}
}
