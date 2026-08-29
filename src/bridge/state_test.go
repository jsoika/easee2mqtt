package bridge

import (
	"reflect"
	"testing"
	"time"
)

// TestMergeStateKeepsUnmentionedFields is the core promise of the partial update
// model: the Easee cloud stream sends one observation per message, so an update
// about the power must leave the status, the energy and the limit alone.
func TestMergeStateKeepsUnmentionedFields(t *testing.T) {
	prev := State{}.
		WithStatus(StatusCharging).
		WithEnabled(true).
		WithPowerW(7400).
		WithEnergyKWh(3.5).
		WithMaxCurrentA(16).
		WithAvailable(true)

	merged := MergeState(prev, State{}.WithPowerW(11040))

	if merged.PowerW == nil || *merged.PowerW != 11040 {
		t.Fatalf("PowerW = %v, want 11040", merged.PowerW)
	}
	if merged.Status == nil || *merged.Status != StatusCharging {
		t.Errorf("Status = %v, want C", merged.Status)
	}
	if merged.Enabled == nil || !*merged.Enabled {
		t.Errorf("Enabled = %v, want true", merged.Enabled)
	}
	if merged.EnergyKWh == nil || *merged.EnergyKWh != 3.5 {
		t.Errorf("EnergyKWh = %v, want 3.5", merged.EnergyKWh)
	}
	if merged.MaxCurrentA == nil || *merged.MaxCurrentA != 16 {
		t.Errorf("MaxCurrentA = %v, want 16", merged.MaxCurrentA)
	}
	if merged.Available == nil || !*merged.Available {
		t.Errorf("Available = %v, want true", merged.Available)
	}
}

// TestMergeStateDoesNotResetToZero: an update that carries no power must not be
// read as "power is 0 W", which a controller would take for "not charging".
func TestMergeStateDoesNotResetToZero(t *testing.T) {
	prev := State{}.WithPowerW(7400).WithEnergyKWh(12.5)

	merged := MergeState(prev, State{}.WithStatus(StatusConnected))

	if merged.PowerW == nil || *merged.PowerW != 7400 {
		t.Errorf("PowerW = %v, want the previous 7400", merged.PowerW)
	}
	if merged.EnergyKWh == nil || *merged.EnergyKWh != 12.5 {
		t.Errorf("EnergyKWh = %v, want the previous 12.5", merged.EnergyKWh)
	}
}

// TestMergeStateOverwritesWithZero: 0 W is a legitimate measurement — a plugged
// in car that has finished charging — and must survive the merge.
func TestMergeStateOverwritesWithZero(t *testing.T) {
	prev := State{}.WithPowerW(7400).WithEnabled(true)

	merged := MergeState(prev, State{}.WithPowerW(0).WithEnabled(false))

	if merged.PowerW == nil || *merged.PowerW != 0 {
		t.Errorf("PowerW = %v, want 0", merged.PowerW)
	}
	if merged.Enabled == nil || *merged.Enabled {
		t.Errorf("Enabled = %v, want false", merged.Enabled)
	}
}

func TestMergeStateIntoEmptyState(t *testing.T) {
	merged := MergeState(State{}, State{}.WithStatus(StatusNotConnected))

	if merged.Status == nil || *merged.Status != StatusNotConnected {
		t.Fatalf("Status = %v, want A", merged.Status)
	}
	for name, field := range map[string]any{
		"Enabled":     merged.Enabled,
		"PowerW":      merged.PowerW,
		"EnergyKWh":   merged.EnergyKWh,
		"MaxCurrentA": merged.MaxCurrentA,
		"Available":   merged.Available,
	} {
		if !reflect.ValueOf(field).IsNil() {
			t.Errorf("%s = %v, want it to stay unknown", name, field)
		}
	}
}

func TestMergeStatePhaseValues(t *testing.T) {
	prev := State{CurrentsA: []float64{16, 16, 16}, VoltagesV: []float64{230, 231, 229}}

	t.Run("nil slice leaves the phases untouched", func(t *testing.T) {
		merged := MergeState(prev, State{}.WithPowerW(11040))
		if !reflect.DeepEqual(merged.CurrentsA, prev.CurrentsA) {
			t.Errorf("CurrentsA = %v, want %v", merged.CurrentsA, prev.CurrentsA)
		}
		if !reflect.DeepEqual(merged.VoltagesV, prev.VoltagesV) {
			t.Errorf("VoltagesV = %v, want %v", merged.VoltagesV, prev.VoltagesV)
		}
	})

	t.Run("new values replace the old ones", func(t *testing.T) {
		merged := MergeState(prev, State{CurrentsA: []float64{6, 6, 6}})
		if !reflect.DeepEqual(merged.CurrentsA, []float64{6, 6, 6}) {
			t.Errorf("CurrentsA = %v, want [6 6 6]", merged.CurrentsA)
		}
	})

	t.Run("empty non-nil slice clears them", func(t *testing.T) {
		merged := MergeState(prev, State{CurrentsA: []float64{}})
		if len(merged.CurrentsA) != 0 {
			t.Errorf("CurrentsA = %v, want it cleared", merged.CurrentsA)
		}
	})
}

func TestMergeStateTimestamp(t *testing.T) {
	earlier := time.Date(2026, 7, 29, 10, 0, 0, 0, time.UTC)
	later := earlier.Add(30 * time.Second)
	prev := State{}.WithStatus(StatusCharging).WithUpdatedAt(earlier)

	t.Run("an update with a timestamp advances it", func(t *testing.T) {
		merged := MergeState(prev, State{}.WithPowerW(7400).WithUpdatedAt(later))
		if !merged.UpdatedAt.Equal(later) {
			t.Errorf("UpdatedAt = %s, want %s", merged.UpdatedAt, later)
		}
	})

	t.Run("an update without one keeps the previous", func(t *testing.T) {
		merged := MergeState(prev, State{}.WithPowerW(7400))
		if !merged.UpdatedAt.Equal(earlier) {
			t.Errorf("UpdatedAt = %s, want %s", merged.UpdatedAt, earlier)
		}
	})
}

// TestMergeStateDoesNotMutateInput guards the pure-function contract: callers
// hold the previous state and merge into it repeatedly.
func TestMergeStateDoesNotMutateInput(t *testing.T) {
	prev := State{}.WithPowerW(7400)
	prevPower := *prev.PowerW

	MergeState(prev, State{}.WithPowerW(0))

	if *prev.PowerW != prevPower {
		t.Errorf("MergeState changed its input: PowerW = %v, want %v", *prev.PowerW, prevPower)
	}
}

func TestStatePayloads(t *testing.T) {
	state := State{
		CurrentsA: []float64{16, 15.5, 0},
		VoltagesV: []float64{230, 231, 229},
	}.
		WithStatus(StatusCharging).
		WithEnabled(true).
		WithPowerW(11040).
		WithEnergyKWh(15.23).
		WithMaxCurrentA(16).
		WithAvailable(true)

	want := map[string]string{
		TopicStatus:     "C",
		TopicEnabled:    "true",
		TopicPower:      "11040",
		TopicEnergy:     "15.23",
		TopicMaxCurrent: "16",
		TopicAvailable:  "true",
		"currents/l1":   "16",
		"currents/l2":   "15.5",
		"currents/l3":   "0",
		"voltages/l1":   "230",
		"voltages/l2":   "231",
		"voltages/l3":   "229",
	}

	if got := state.Payloads(); !reflect.DeepEqual(got, want) {
		t.Errorf("Payloads() = %#v, want %#v", got, want)
	}
}

// TestStatePayloadsOmitsUnknownFields: a topic that never gets a value is better
// than one carrying a placeholder a consumer cannot tell from a measurement.
func TestStatePayloadsOmitsUnknownFields(t *testing.T) {
	got := State{}.WithStatus(StatusNotConnected).Payloads()

	want := map[string]string{TopicStatus: "A"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Payloads() = %#v, want %#v", got, want)
	}
}

func TestStatePayloadsEmptyState(t *testing.T) {
	if got := (State{}).Payloads(); len(got) != 0 {
		t.Errorf("Payloads() = %#v, want no entries", got)
	}
}

// TestStatePayloadsDropsExtraPhases: a fourth value has no topic in the schema
// and must not invent one.
func TestStatePayloadsDropsExtraPhases(t *testing.T) {
	got := State{CurrentsA: []float64{16, 16, 16, 16}}.Payloads()

	if len(got) != PhaseCount {
		t.Errorf("Payloads() = %#v, want %d entries", got, PhaseCount)
	}
	if _, ok := got["currents/l4"]; ok {
		t.Error("Payloads() published a fourth phase")
	}
}

// TestOfflineStateOverridesLiveValues pins what a lost connection publishes:
// status F and no power, because evcc cannot see the available topic and would
// otherwise keep regulating a charger nobody can reach.
func TestOfflineStateOverridesLiveValues(t *testing.T) {
	live := State{}.
		WithStatus(StatusCharging).
		WithEnabled(true).
		WithPowerW(11040).
		WithEnergyKWh(15.23).
		WithMaxCurrentA(16).
		WithAvailable(true)

	merged := MergeState(live, OfflineState())

	if merged.Status == nil || *merged.Status != StatusError {
		t.Errorf("Status = %v, want F", merged.Status)
	}
	if merged.Enabled == nil || *merged.Enabled {
		t.Errorf("Enabled = %v, want false", merged.Enabled)
	}
	if merged.PowerW == nil || *merged.PowerW != 0 {
		t.Errorf("PowerW = %v, want 0", merged.PowerW)
	}
	if merged.Available == nil || *merged.Available {
		t.Errorf("Available = %v, want false", merged.Available)
	}
	// The limit is what the bridge re-applies once the charger is back.
	if merged.MaxCurrentA == nil || *merged.MaxCurrentA != 16 {
		t.Errorf("MaxCurrentA = %v, want the remembered 16", merged.MaxCurrentA)
	}
	if merged.EnergyKWh == nil || *merged.EnergyKWh != 15.23 {
		t.Errorf("EnergyKWh = %v, want the last known 15.23", merged.EnergyKWh)
	}
}
