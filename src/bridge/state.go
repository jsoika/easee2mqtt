package bridge

import (
	"fmt"
	"time"
)

// PhaseCount is the number of AC phases the topic schema covers. Both backends
// report per phase values for at most a three phase connection.
const PhaseCount = 3

// State is everything the bridge knows about one charger, in the form the MQTT
// layer publishes it. It is the single state model of the project: every
// backend fills this type and nothing below internal/bridge knows which backend
// produced a value.
//
// Every field is a pointer or a nil-able slice, and nil means "not known", not
// "zero". That distinction is what makes partial updates possible: the Easee
// cloud stream delivers a single observation at a time — one message carries the
// power and nothing else — so a full-state struct would reset every other field
// to its zero value on every message. A missing power must stay missing instead
// of being published as 0 W, which a controller would read as "not charging".
type State struct {
	Status      *ChargerStatus
	Enabled     *bool
	PowerW      *float64
	EnergyKWh   *float64
	MaxCurrentA *float64
	Available   *bool
	// CurrentsA and VoltagesV hold the per phase measurements in phase order
	// (L1, L2, L3). They are published only by backends that report them.
	CurrentsA []float64
	VoltagesV []float64
	// UpdatedAt is when this state was last touched. It is set by MergeState
	// from the update, so the staleness checks work on merged state alone.
	UpdatedAt time.Time
}

// The With* builders exist so a backend can express "this message says only
// that the power is 7400 W" as one expression, instead of taking the address of
// a temporary variable at every call site.

// WithStatus returns a copy that reports the charger status.
func (s State) WithStatus(status ChargerStatus) State {
	s.Status = &status
	return s
}

// WithEnabled returns a copy that reports whether charging is enabled.
func (s State) WithEnabled(enabled bool) State {
	s.Enabled = &enabled
	return s
}

// WithPowerW returns a copy that reports the active power in watts.
func (s State) WithPowerW(power float64) State {
	s.PowerW = &power
	return s
}

// WithEnergyKWh returns a copy that reports the session energy in kWh.
func (s State) WithEnergyKWh(energy float64) State {
	s.EnergyKWh = &energy
	return s
}

// WithMaxCurrentA returns a copy that reports the current limit in amperes.
func (s State) WithMaxCurrentA(amps float64) State {
	s.MaxCurrentA = &amps
	return s
}

// WithAvailable returns a copy that reports whether the charger is reachable.
func (s State) WithAvailable(available bool) State {
	s.Available = &available
	return s
}

// WithUpdatedAt returns a copy stamped with the time of the update.
func (s State) WithUpdatedAt(at time.Time) State {
	s.UpdatedAt = at
	return s
}

// MergeState folds a partial update into the state known so far.
//
// Only the fields the update actually carries are taken over; everything else
// keeps its previous value. This is the rule the whole partial update model
// rests on — an observation about the power must never erase the status.
//
// A nil slice means "no phase values in this update"; a non-nil but empty slice
// clears them, which is how a backend says the values are gone. The timestamp is
// taken from the update when it has one, so the caller decides what "now" means
// and this function stays pure.
func MergeState(prev, update State) State {
	merged := prev

	if update.Status != nil {
		merged.Status = update.Status
	}
	if update.Enabled != nil {
		merged.Enabled = update.Enabled
	}
	if update.PowerW != nil {
		merged.PowerW = update.PowerW
	}
	if update.EnergyKWh != nil {
		merged.EnergyKWh = update.EnergyKWh
	}
	if update.MaxCurrentA != nil {
		merged.MaxCurrentA = update.MaxCurrentA
	}
	if update.Available != nil {
		merged.Available = update.Available
	}
	if update.CurrentsA != nil {
		merged.CurrentsA = update.CurrentsA
	}
	if update.VoltagesV != nil {
		merged.VoltagesV = update.VoltagesV
	}
	if !update.UpdatedAt.IsZero() {
		merged.UpdatedAt = update.UpdatedAt
	}

	return merged
}

// Payloads renders the known part of the state as MQTT topic suffix to payload.
// Fields that are still unknown produce no entry at all, so a consumer never
// sees a placeholder value it cannot distinguish from a measurement.
func (s State) Payloads() map[string]string {
	payloads := make(map[string]string, 6+2*PhaseCount)

	if s.Status != nil {
		payloads[TopicStatus] = string(*s.Status)
	}
	if s.Enabled != nil {
		payloads[TopicEnabled] = FormatBool(*s.Enabled)
	}
	if s.PowerW != nil {
		payloads[TopicPower] = FormatNumber(*s.PowerW)
	}
	if s.EnergyKWh != nil {
		payloads[TopicEnergy] = FormatNumber(*s.EnergyKWh)
	}
	if s.MaxCurrentA != nil {
		payloads[TopicMaxCurrent] = FormatNumber(*s.MaxCurrentA)
	}
	if s.Available != nil {
		payloads[TopicAvailable] = FormatBool(*s.Available)
	}
	addPhasePayloads(payloads, TopicCurrents, s.CurrentsA)
	addPhasePayloads(payloads, TopicVoltages, s.VoltagesV)

	return payloads
}

// addPhasePayloads writes one topic per reported phase. Phases beyond PhaseCount
// are dropped rather than published under an invented topic: the schema covers a
// three phase connection and a fourth value would have nowhere to go.
func addPhasePayloads(payloads map[string]string, base string, values []float64) {
	for i, value := range values {
		if i >= PhaseCount {
			return
		}
		payloads[PhaseTopic(base, i+1)] = FormatNumber(value)
	}
}

// PhaseTopic builds the per phase topic suffix, e.g. PhaseTopic(TopicCurrents, 1)
// == "currents/l1". evcc's custom charger takes currents and voltages as a list
// of three separate sources, so each phase needs its own topic.
func PhaseTopic(base string, phase int) string {
	return fmt.Sprintf("%s/l%d", base, phase)
}

// OfflineState is what the bridge publishes about a charger it has lost contact
// with.
//
// The last live values must not stay on the topics: a retained status C with
// enabled true describes a charging session nobody can stop any more, and the
// periodic republish would keep asserting it. evcc's custom charger has no
// property for availability at all — its supported list is status, enabled,
// enable, maxcurrent, power, energy, phases, currents, voltages, soc and
// limitsoc — so the last will on the available topic is invisible to it.
// enabled=false and power=0 alongside StatusError are what say "this charger
// cannot charge right now"; StatusError itself only resolves to evcc's "B",
// evcc has no letter of its own for "cannot charge" (see status.go).
//
// The current limit is deliberately not part of this: it is what the bridge will
// re-apply once the charger is back, and blanking it would lose that.
func OfflineState() State {
	return State{}.
		WithStatus(StatusError).
		WithEnabled(false).
		WithPowerW(0).
		WithAvailable(false)
}
