package bridge

import (
	"reflect"
	"testing"
)

// TestConvertStreamValueBool covers the spellings from
// pyeasee/utils.py: convert_stream_data. The stream sends "1", not "true", so a
// plain strconv.ParseBool would get every boolean observation wrong.
func TestConvertStreamValueBool(t *testing.T) {
	tests := []struct {
		raw  string
		want bool
	}{
		{raw: "1", want: true},
		{raw: "true", want: true},
		{raw: "True", want: true},
		{raw: "TRUE", want: true},
		{raw: "on", want: true},
		{raw: "On", want: true},
		{raw: "yes", want: true},
		{raw: "YES", want: true},
		{raw: " 1 ", want: true},
		{raw: "0", want: false},
		{raw: "false", want: false},
		{raw: "off", want: false},
		{raw: "no", want: false},
		{raw: "", want: false},
		{raw: "2", want: false},
		{raw: "anything else", want: false},
	}

	for _, tc := range tests {
		t.Run(tc.raw, func(t *testing.T) {
			got, err := ConvertStreamValue(ObservationBool, tc.raw)
			if err != nil {
				t.Fatalf("ConvertStreamValue(bool, %q) unexpected error: %v", tc.raw, err)
			}
			if got.Bool != tc.want {
				t.Errorf("ConvertStreamValue(bool, %q).Bool = %t, want %t", tc.raw, got.Bool, tc.want)
			}
		})
	}
}

func TestConvertStreamValueNumbers(t *testing.T) {
	t.Run("double", func(t *testing.T) {
		got, err := ConvertStreamValue(ObservationDouble, "3.14")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.Double != 3.14 {
			t.Errorf("Double = %v, want 3.14", got.Double)
		}
		if number, ok := got.Number(); !ok || number != 3.14 {
			t.Errorf("Number() = %v, %t, want 3.14, true", number, ok)
		}
	})

	t.Run("negative double for export", func(t *testing.T) {
		got, err := ConvertStreamValue(ObservationDouble, "-4.2")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.Double != -4.2 {
			t.Errorf("Double = %v, want -4.2", got.Double)
		}
	})

	t.Run("integer", func(t *testing.T) {
		got, err := ConvertStreamValue(ObservationInteger, "3")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.Integer != 3 {
			t.Errorf("Integer = %d, want 3", got.Integer)
		}
		// Numeric observations are compared as floats everywhere else.
		if number, ok := got.Number(); !ok || number != 3 {
			t.Errorf("Number() = %v, %t, want 3, true", number, ok)
		}
	})

	t.Run("a double is not accepted as an integer", func(t *testing.T) {
		if _, err := ConvertStreamValue(ObservationInteger, "3.14"); err == nil {
			t.Error("ConvertStreamValue(int, \"3.14\") error = nil, want one")
		}
	})

	t.Run("text is not a number", func(t *testing.T) {
		if _, err := ConvertStreamValue(ObservationDouble, "n/a"); err == nil {
			t.Error("ConvertStreamValue(double, \"n/a\") error = nil, want one")
		}
	})
}

// TestConvertStreamValuePassesTextThrough: the types this bridge does not
// interpret must arrive unchanged, not empty.
func TestConvertStreamValuePassesTextThrough(t *testing.T) {
	for _, dataType := range []ObservationDataType{ObservationString, ObservationBinary, ObservationPosition, ObservationDataType(99)} {
		got, err := ConvertStreamValue(dataType, "EH123456")
		if err != nil {
			t.Fatalf("ConvertStreamValue(%d): %v", dataType, err)
		}
		if got.String != "EH123456" {
			t.Errorf("ConvertStreamValue(%d).String = %q, want %q", dataType, got.String, "EH123456")
		}
		if _, ok := got.Number(); ok {
			t.Errorf("ConvertStreamValue(%d).Number() reported a number for text", dataType)
		}
	}
}

// observationOf is a shorthand for building a decoded observation in tests.
func observationOf(t *testing.T, id int, dataType ObservationDataType, raw string) Observation {
	t.Helper()
	value, err := ConvertStreamValue(dataType, raw)
	if err != nil {
		t.Fatalf("ConvertStreamValue(%d, %q): %v", dataType, raw, err)
	}
	return Observation{ChargerID: "EH123456", ID: id, Value: value}
}

func TestMapObservationOpMode(t *testing.T) {
	obs := observationOf(t, ObsChargerOpMode, ObservationInteger, "3")

	got, err := MapObservation(obs, State{})
	if err != nil {
		t.Fatalf("MapObservation: %v", err)
	}
	if !got.Handled {
		t.Fatal("chargerOpMode was not handled")
	}
	if got.Update.Status == nil || *got.Update.Status != StatusCharging {
		t.Errorf("Status = %v, want C", got.Update.Status)
	}
	if got.Update.Enabled == nil || !*got.Update.Enabled {
		t.Errorf("Enabled = %v, want true", got.Update.Enabled)
	}
}

// TestMapObservationOpModeFaultIsDiagnosed: a fault must reach the log in plain
// text, not only as an F on a topic.
func TestMapObservationOpModeFaultIsDiagnosed(t *testing.T) {
	got, err := MapObservation(observationOf(t, ObsChargerOpMode, ObservationInteger, "161"), State{})
	if err != nil {
		t.Fatalf("MapObservation: %v", err)
	}
	if got.Diagnostic == "" {
		t.Error("a fault mode produced no diagnostic line")
	}
	if got.Update.Status == nil || *got.Update.Status != StatusError {
		t.Errorf("Status = %v, want F", got.Update.Status)
	}
}

// TestMapObservationPowerConvertsKilowatts is the conversion most likely to be
// wrong by a factor of a thousand: the observation is kW, the topic is W.
func TestMapObservationPowerConvertsKilowatts(t *testing.T) {
	got, err := MapObservation(observationOf(t, ObsTotalPower, ObservationDouble, "11.04"), State{})
	if err != nil {
		t.Fatalf("MapObservation: %v", err)
	}
	if got.Update.PowerW == nil {
		t.Fatal("no power in the update")
	}
	if *got.Update.PowerW != 11040 {
		t.Errorf("PowerW = %v, want 11040", *got.Update.PowerW)
	}
}

func TestMapObservationEnergyStaysKWh(t *testing.T) {
	got, err := MapObservation(observationOf(t, ObsSessionEnergy, ObservationDouble, "15.23"), State{})
	if err != nil {
		t.Fatalf("MapObservation: %v", err)
	}
	if got.Update.EnergyKWh == nil || *got.Update.EnergyKWh != 15.23 {
		t.Errorf("EnergyKWh = %v, want 15.23", got.Update.EnergyKWh)
	}
}

// TestMapObservationMaxCurrentSources separates the two current observations:
// 48 is the confirmed setpoint and belongs on the topic, 47 is the hardware
// ceiling and must not be published as if a controller had asked for it.
func TestMapObservationMaxCurrentSources(t *testing.T) {
	t.Run("48 dynamicChargerCurrent is the published limit", func(t *testing.T) {
		got, err := MapObservation(observationOf(t, ObsDynamicChargerCurrent, ObservationDouble, "16"), State{})
		if err != nil {
			t.Fatalf("MapObservation: %v", err)
		}
		if got.Update.MaxCurrentA == nil || *got.Update.MaxCurrentA != 16 {
			t.Errorf("MaxCurrentA = %v, want 16", got.Update.MaxCurrentA)
		}
		if got.MaxChargerCurrentA != nil {
			t.Error("observation 48 also reported a hardware ceiling")
		}
	})

	t.Run("47 maxChargerCurrent is the clamp, not a topic", func(t *testing.T) {
		got, err := MapObservation(observationOf(t, ObsMaxChargerCurrent, ObservationDouble, "32"), State{})
		if err != nil {
			t.Fatalf("MapObservation: %v", err)
		}
		if got.MaxChargerCurrentA == nil || *got.MaxChargerCurrentA != 32 {
			t.Errorf("MaxChargerCurrentA = %v, want 32", got.MaxChargerCurrentA)
		}
		if len(got.Update.Payloads()) != 0 {
			t.Errorf("observation 47 published %v, want nothing", got.Update.Payloads())
		}
	})
}

// TestMapObservationPhaseValues: the phases arrive one at a time, so an update
// about L2 must keep L1 and L3.
func TestMapObservationPhaseValues(t *testing.T) {
	prev := State{CurrentsA: []float64{16, 16, 16}}

	got, err := MapObservation(observationOf(t, ObsInCurrentT4, ObservationDouble, "6.5"), prev)
	if err != nil {
		t.Fatalf("MapObservation: %v", err)
	}
	if want := []float64{16, 6.5, 16}; !reflect.DeepEqual(got.Update.CurrentsA, want) {
		t.Errorf("CurrentsA = %v, want %v", got.Update.CurrentsA, want)
	}

	// And the previous state must not have been written through.
	if !reflect.DeepEqual(prev.CurrentsA, []float64{16, 16, 16}) {
		t.Errorf("the previous state was modified: %v", prev.CurrentsA)
	}
}

func TestMapObservationPhaseMapping(t *testing.T) {
	tests := []struct {
		id    int
		phase int
	}{
		{id: ObsInCurrentT3, phase: 1},
		{id: ObsInCurrentT4, phase: 2},
		{id: ObsInCurrentT5, phase: 3},
	}

	for _, tc := range tests {
		got, err := MapObservation(observationOf(t, tc.id, ObservationDouble, "7"), State{})
		if err != nil {
			t.Fatalf("MapObservation(%d): %v", tc.id, err)
		}
		if len(got.Update.CurrentsA) != PhaseCount {
			t.Fatalf("observation %d produced %d phases, want %d", tc.id, len(got.Update.CurrentsA), PhaseCount)
		}
		if got.Update.CurrentsA[tc.phase-1] != 7 {
			t.Errorf("observation %d wrote phase %v, want L%d", tc.id, got.Update.CurrentsA, tc.phase)
		}
	}

	voltages := []struct {
		id    int
		phase int
	}{
		{id: ObsInVoltT2T3, phase: 1},
		{id: ObsInVoltT2T4, phase: 2},
		{id: ObsInVoltT2T5, phase: 3},
	}
	for _, tc := range voltages {
		got, err := MapObservation(observationOf(t, tc.id, ObservationDouble, "230"), State{})
		if err != nil {
			t.Fatalf("MapObservation(%d): %v", tc.id, err)
		}
		if got.Update.VoltagesV[tc.phase-1] != 230 {
			t.Errorf("observation %d wrote phase %v, want L%d", tc.id, got.Update.VoltagesV, tc.phase)
		}
	}
}

// TestMapObservationNeutralCurrentIsNotAPhase: T2 is the neutral conductor and
// must not land on a phase topic.
func TestMapObservationNeutralCurrentIsNotAPhase(t *testing.T) {
	got, err := MapObservation(observationOf(t, ObsInCurrentT2, ObservationDouble, "0.4"), State{})
	if err != nil {
		t.Fatalf("MapObservation: %v", err)
	}
	if !got.Handled {
		t.Error("the neutral current was reported as an unknown observation")
	}
	if len(got.Update.CurrentsA) != 0 {
		t.Errorf("the neutral current landed on the phase topics: %v", got.Update.CurrentsA)
	}
}

// TestMapObservationUnknownIDIsDropped: the stream carries hundreds of ids and
// an unmapped one is normal traffic, not a failure.
func TestMapObservationUnknownIDIsDropped(t *testing.T) {
	got, err := MapObservation(observationOf(t, 999, ObservationDouble, "1"), State{})
	if err != nil {
		t.Fatalf("MapObservation(999) error = %v, want nil", err)
	}
	if got.Handled {
		t.Error("an unmapped observation id was reported as handled")
	}
	if len(got.Update.Payloads()) != 0 {
		t.Errorf("an unmapped observation produced %v", got.Update.Payloads())
	}
}

// TestMapObservationWrongTypeIsAnError: a mapped id arriving as text is a
// protocol misunderstanding and must not be silently skipped.
func TestMapObservationWrongTypeIsAnError(t *testing.T) {
	for _, id := range []int{ObsChargerOpMode, ObsTotalPower, ObsSessionEnergy, ObsDynamicChargerCurrent, ObsMaxChargerCurrent, ObsInCurrentT3, ObsInVoltT2T3} {
		obs := observationOf(t, id, ObservationString, "not a number")
		if _, err := MapObservation(obs, State{}); err == nil {
			t.Errorf("MapObservation(%d) with a string value: error = nil, want one", id)
		}
	}
}

// TestMapObservationChargerSwitchedOff: a charger disabled in the account
// ignores every command, which has to be visible rather than looking like a
// charger that simply never starts.
func TestMapObservationChargerSwitchedOff(t *testing.T) {
	got, err := MapObservation(observationOf(t, ObsIsEnabled, ObservationBool, "0"), State{})
	if err != nil {
		t.Fatalf("MapObservation: %v", err)
	}
	if got.Diagnostic == "" {
		t.Error("isEnabled=false produced no diagnostic line")
	}
	if got.Update.Status == nil || *got.Update.Status != StatusError {
		t.Errorf("Status = %v, want F", got.Update.Status)
	}

	on, err := MapObservation(observationOf(t, ObsIsEnabled, ObservationBool, "1"), State{})
	if err != nil {
		t.Fatalf("MapObservation: %v", err)
	}
	if len(on.Update.Payloads()) != 0 {
		t.Errorf("isEnabled=true published %v, want nothing — the op mode decides", on.Update.Payloads())
	}
}

func TestMapObservationReasonForNoCurrent(t *testing.T) {
	got, err := MapObservation(observationOf(t, ObsReasonForNoCurrent, ObservationInteger, "52"), State{})
	if err != nil {
		t.Fatalf("MapObservation: %v", err)
	}
	if got.Diagnostic == "" {
		t.Error("reasonForNoCurrent produced no diagnostic line")
	}
	if len(got.Update.Payloads()) != 0 {
		t.Errorf("reasonForNoCurrent published %v, want nothing", got.Update.Payloads())
	}
}
