package bridge

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// ObservationDataType is the dataType field of a stream message. The Easee
// stream sends every value as a string and states its real type separately, so
// without this conversion every measurement is a string and every comparison a
// lexical one.
// Ported from nordicopen/pyeasee, utils.py: convert_stream_data.
type ObservationDataType int

const (
	ObservationBinary   ObservationDataType = 1
	ObservationBool     ObservationDataType = 2
	ObservationDouble   ObservationDataType = 3
	ObservationInteger  ObservationDataType = 4
	ObservationPosition ObservationDataType = 5
	ObservationString   ObservationDataType = 6
)

// Observation IDs of an Easee charger, from nordicopen/pyeasee, const.py:
// ChargerStreamData. Only the ones this bridge acts on are listed; the stream
// carries roughly three hundred.
const (
	// ObsIsEnabled says whether the charger is switched on in the account at
	// all. A disabled charger cannot charge no matter what is commanded.
	ObsIsEnabled = 31
	// ObsMaxChargerCurrent is the ceiling the hardware enforces. It is the upper
	// bound for clamping, not something to publish.
	ObsMaxChargerCurrent = 47
	// ObsDynamicChargerCurrent is the setpoint the charger has accepted. This,
	// not the value the bridge sent, is what the maxcurrent topic reports.
	ObsDynamicChargerCurrent = 48
	// ObsReasonForNoCurrent explains a charger sitting at 0 A. Diagnosis only.
	ObsReasonForNoCurrent = 96
	// ObsChargerOpMode is the operating mode, see MapOpMode.
	ObsChargerOpMode = 109
	// ObsOutputCurrent is the setpoint actually in force at the outlet.
	ObsOutputCurrent = 114
	// ObsTotalPower is the active power — in kW, while the topic is in W.
	ObsTotalPower = 120
	// ObsSessionEnergy is the energy of the running session in kWh.
	ObsSessionEnergy = 121
	// ObsEnergyPerHour and ObsLifetimeEnergy are read for the log only.
	ObsEnergyPerHour  = 122
	ObsLifetimeEnergy = 124

	// Per phase currents. The Easee terminals are T1 = PE, T2 = N, T3..T5 =
	// L1..L3, so the three phase currents are T3, T4 and T5; T2 carries the
	// neutral current and is not a phase.
	ObsInCurrentT2 = 182
	ObsInCurrentT3 = 183
	ObsInCurrentT4 = 184
	ObsInCurrentT5 = 185

	// Per phase voltages, measured against neutral (T2): T2-T3 is L1-N and so
	// on. The remaining pairs in 190..199 are line to line or against PE and
	// have no topic in this schema.
	ObsInVoltT2T3 = 194
	ObsInVoltT2T4 = 195
	ObsInVoltT2T5 = 196
)

// ObservationValue is a stream value after it has been given its real type.
type ObservationValue struct {
	DataType ObservationDataType
	Bool     bool
	Double   float64
	Integer  int64
	String   string
}

// Observation is one decoded stream message.
type Observation struct {
	// ChargerID is the "mid" field of the message.
	ChargerID string
	// ID is the observation id, the "id" field.
	ID int
	// Value is the typed value.
	Value ObservationValue
	// Timestamp is when the charger observed it.
	Timestamp time.Time
}

// ConvertStreamValue gives a raw stream value its real type.
//
// Ported from nordicopen/pyeasee, utils.py: convert_stream_data. The boolean
// spellings matter: the stream sends "1" for true, and a plain
// strconv.ParseBool would reject "on" and "yes", which the charger also uses.
// Anything a boolean does not recognise is false rather than an error — that is
// the upstream behaviour, and a charger reporting an odd spelling should not
// take the whole message down.
func ConvertStreamValue(dataType ObservationDataType, raw string) (ObservationValue, error) {
	value := ObservationValue{DataType: dataType, String: raw}

	switch dataType {
	case ObservationBool:
		switch strings.ToLower(strings.TrimSpace(raw)) {
		case "1", "true", "on", "yes":
			value.Bool = true
		}
		return value, nil

	case ObservationDouble:
		number, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
		if err != nil {
			return ObservationValue{}, fmt.Errorf("stream value %q is not a double: %w", raw, err)
		}
		value.Double = number
		return value, nil

	case ObservationInteger:
		number, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
		if err != nil {
			return ObservationValue{}, fmt.Errorf("stream value %q is not an integer: %w", raw, err)
		}
		value.Integer = number
		value.Double = float64(number)
		return value, nil

	default:
		// Binary, position and string all arrive as text and are passed through.
		return value, nil
	}
}

// Number returns the value as a float, whatever numeric type it arrived as.
func (v ObservationValue) Number() (float64, bool) {
	switch v.DataType {
	case ObservationDouble, ObservationInteger:
		return v.Double, true
	default:
		return 0, false
	}
}

// ObservationResult is what one observation means.
type ObservationResult struct {
	// Update is the partial state to merge, empty when the observation changes
	// nothing publishable.
	Update State
	// Handled is false for observation ids this bridge has no rule for. That is
	// not an error: the stream carries hundreds of them.
	Handled bool
	// MaxChargerCurrentA is set by observation 47, the hardware ceiling. It is
	// not published; the caller uses it to clamp setpoints.
	MaxChargerCurrentA *float64
	// Diagnostic is a line worth logging — the reason for no current, a fault
	// mode — rather than publishing.
	Diagnostic string
}

// MapObservation turns one observation into a partial state update.
//
// prev is the state known so far, needed because the per phase values arrive one
// phase at a time while the state carries them as one slice: without the
// previous values, a message about L2 would blank L1 and L3.
//
// An id this bridge does not map returns Handled false and no error. An id it
// does map but whose value has the wrong type is an error: that is a
// misunderstanding of the protocol, not an unremarkable extra field.
func MapObservation(obs Observation, prev State) (ObservationResult, error) {
	var result ObservationResult

	switch obs.ID {
	case ObsChargerOpMode:
		mode, ok := obs.Value.Number()
		if !ok {
			return result, fmt.Errorf("observation %d (chargerOpMode) is not numeric", obs.ID)
		}
		mapping, err := MapOpMode(ChargerOpMode(int(mode)))
		result.Handled = true
		result.Update = State{}.WithStatus(mapping.Status).WithEnabled(mapping.Enabled)
		if mapping.Fault {
			result.Diagnostic = "charger operating mode " + mapping.Name
		}
		return result, err

	case ObsTotalPower:
		kilowatts, ok := obs.Value.Number()
		if !ok {
			return result, fmt.Errorf("observation %d (totalPower) is not numeric", obs.ID)
		}
		// The observation is in kW, the topic in W. This is the single place
		// that conversion happens for the cloud backend.
		result.Handled = true
		result.Update = State{}.WithPowerW(kilowatts * 1000)
		return result, nil

	case ObsSessionEnergy:
		kwh, ok := obs.Value.Number()
		if !ok {
			return result, fmt.Errorf("observation %d (sessionEnergy) is not numeric", obs.ID)
		}
		result.Handled = true
		result.Update = State{}.WithEnergyKWh(kwh)
		return result, nil

	case ObsDynamicChargerCurrent:
		amps, ok := obs.Value.Number()
		if !ok {
			return result, fmt.Errorf("observation %d (dynamicChargerCurrent) is not numeric", obs.ID)
		}
		// The confirmed setpoint, which is what the topic promises — not the
		// value the bridge asked for.
		result.Handled = true
		result.Update = State{}.WithMaxCurrentA(amps)
		return result, nil

	case ObsMaxChargerCurrent:
		amps, ok := obs.Value.Number()
		if !ok {
			return result, fmt.Errorf("observation %d (maxChargerCurrent) is not numeric", obs.ID)
		}
		result.Handled = true
		result.MaxChargerCurrentA = &amps
		return result, nil

	case ObsInCurrentT3, ObsInCurrentT4, ObsInCurrentT5:
		amps, ok := obs.Value.Number()
		if !ok {
			return result, fmt.Errorf("observation %d (phase current) is not numeric", obs.ID)
		}
		phase := obs.ID - ObsInCurrentT3 + 1
		result.Handled = true
		result.Update = State{CurrentsA: withPhaseValue(prev.CurrentsA, phase, amps)}
		return result, nil

	case ObsInVoltT2T3, ObsInVoltT2T4, ObsInVoltT2T5:
		volts, ok := obs.Value.Number()
		if !ok {
			return result, fmt.Errorf("observation %d (phase voltage) is not numeric", obs.ID)
		}
		phase := obs.ID - ObsInVoltT2T3 + 1
		result.Handled = true
		result.Update = State{VoltagesV: withPhaseValue(prev.VoltagesV, phase, volts)}
		return result, nil

	case ObsIsEnabled:
		result.Handled = true
		if obs.Value.DataType == ObservationBool && !obs.Value.Bool {
			// Not a fault, but the single most common reason a charger ignores
			// everything: switched off in the Easee account.
			result.Diagnostic = "charger is switched off in the Easee account (isEnabled=false)"
			result.Update = State{}.WithStatus(StatusError).WithEnabled(false)
		}
		return result, nil

	case ObsReasonForNoCurrent:
		result.Handled = true
		result.Diagnostic = "reasonForNoCurrent=" + obs.Value.String
		return result, nil

	case ObsOutputCurrent, ObsEnergyPerHour, ObsLifetimeEnergy, ObsInCurrentT2:
		// Read and acknowledged, but not part of the topic contract. Listed
		// explicitly so they do not show up as unknown ids in the log.
		result.Handled = true
		return result, nil

	default:
		return result, nil
	}
}

// withPhaseValue returns a copy of values with the given phase (1-based) set,
// growing the slice to the full phase count if needed.
//
// A copy rather than a write in place: the previous slice belongs to the state
// the caller still holds, and MergeState is supposed to be the only thing that
// changes it.
func withPhaseValue(values []float64, phase int, value float64) []float64 {
	if phase < 1 || phase > PhaseCount {
		return values
	}

	updated := make([]float64, PhaseCount)
	copy(updated, values)
	updated[phase-1] = value
	return updated
}
