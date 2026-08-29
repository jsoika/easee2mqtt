package bridge

import (
	"strings"
	"testing"
)

// TestMapOpMode covers the documented operating-mode table (see docs/DESIGN.md
// "Status mapping") verbatim, so a change to the mapping has to be a deliberate one.
func TestMapOpMode(t *testing.T) {
	tests := []struct {
		mode        ChargerOpMode
		wantName    string
		wantStatus  ChargerStatus
		wantEnabled bool
		wantFault   bool
	}{
		{mode: 1, wantName: "DISCONNECTED", wantStatus: StatusNotConnected},
		{mode: 2, wantName: "AWAITING_START", wantStatus: StatusConnected},
		{mode: 3, wantName: "CHARGING", wantStatus: StatusCharging, wantEnabled: true},
		{mode: 4, wantName: "COMPLETED", wantStatus: StatusConnected, wantEnabled: true},
		{mode: 6, wantName: "READY_TO_CHARGE", wantStatus: StatusConnected, wantEnabled: true},
		{mode: 7, wantName: "AWAITING_AUTHORIZATION", wantStatus: StatusConnected},
		{mode: 8, wantName: "DE_AUTHORIZING", wantStatus: StatusConnected},
		{mode: 103, wantName: "AWAITING_LOAD_BALANCING", wantStatus: StatusConnected},
		{mode: 105, wantName: "AWAITING_SMART_START", wantStatus: StatusConnected},
		{mode: 106, wantName: "AWAITING_SCHEDULED_START", wantStatus: StatusConnected},
		{mode: 108, wantName: "PAUSED_DUE_TO_EQUALIZER", wantStatus: StatusConnected},
		{mode: 0, wantName: "OFFLINE", wantStatus: StatusError, wantFault: true},
		{mode: 102, wantName: "OFFLINE", wantStatus: StatusError, wantFault: true},
		{mode: 5, wantName: "ERROR", wantStatus: StatusError, wantFault: true},
	}

	for _, tc := range tests {
		t.Run(tc.wantName, func(t *testing.T) {
			got, err := MapOpMode(tc.mode)
			if err != nil {
				t.Fatalf("MapOpMode(%d) unexpected error: %v", tc.mode, err)
			}
			if got.Name != tc.wantName {
				t.Errorf("Name = %q, want %q", got.Name, tc.wantName)
			}
			if got.Status != tc.wantStatus {
				t.Errorf("Status = %q, want %q", got.Status, tc.wantStatus)
			}
			if got.Enabled != tc.wantEnabled {
				t.Errorf("Enabled = %t, want %t", got.Enabled, tc.wantEnabled)
			}
			if got.Fault != tc.wantFault {
				t.Errorf("Fault = %t, want %t", got.Fault, tc.wantFault)
			}
		})
	}
}

// TestMapOpModeFaultRange: 157..161 must be readable in the log, not just a
// number, and must never look like a charger that can charge.
func TestMapOpModeFaultRange(t *testing.T) {
	for mode := ChargerOpMode(157); mode <= 161; mode++ {
		got, err := MapOpMode(mode)
		if err != nil {
			t.Errorf("MapOpMode(%d) unexpected error: %v", mode, err)
			continue
		}
		if got.Status != StatusError {
			t.Errorf("MapOpMode(%d).Status = %q, want F", mode, got.Status)
		}
		if got.Enabled {
			t.Errorf("MapOpMode(%d).Enabled = true, want false", mode)
		}
		if !got.Fault {
			t.Errorf("MapOpMode(%d).Fault = false, want it logged", mode)
		}
		if !strings.Contains(got.Name, "ERROR") {
			t.Errorf("MapOpMode(%d).Name = %q, want readable text, not just the code", mode, got.Name)
		}
		if !strings.Contains(got.Name, "PEN") {
			t.Errorf("MapOpMode(%d).Name = %q, want the PEN fault named", mode, got.Name)
		}
	}
}

// TestMapOpModeUnknown: an unmapped mode must error and must not report a letter
// that invites a controller to start a session.
func TestMapOpModeUnknown(t *testing.T) {
	for _, mode := range []ChargerOpMode{-1, 9, 50, 104, 156, 162, 999} {
		got, err := MapOpMode(mode)
		if err == nil {
			t.Errorf("MapOpMode(%d) error = nil, want one", mode)
		}
		if got.Status != StatusError {
			t.Errorf("MapOpMode(%d).Status = %q, want F", mode, got.Status)
		}
		if got.Enabled {
			t.Errorf("MapOpMode(%d).Enabled = true, want false", mode)
		}
		if !strings.Contains(got.Name, "999") && mode == 999 {
			t.Errorf("MapOpMode(999).Name = %q, want the raw value in it", got.Name)
		}
	}
}

// TestOpModeEnabledFollowsTheCharger pins the rule from S-05: the modes where
// the charger is holding back are not enabled, however recently a controller
// asked for it.
func TestOpModeEnabledFollowsTheCharger(t *testing.T) {
	holdingBack := []ChargerOpMode{
		OpModeAwaitingStart,
		OpModeAwaitingLoadBalancing,
		OpModeAwaitingSmartStart,
		OpModeAwaitingScheduledStart,
		OpModePausedDueToEqualizer,
		OpModeAwaitingAuthorization,
	}

	for _, mode := range holdingBack {
		got, err := MapOpMode(mode)
		if err != nil {
			t.Fatalf("MapOpMode(%d): %v", mode, err)
		}
		if got.Enabled {
			t.Errorf("%s reports enabled = true, want false", got.Name)
		}
		if got.Status != StatusConnected {
			t.Errorf("%s reports status %q, want B — the car is plugged in, it just is not charging", got.Name, got.Status)
		}
	}
}

// TestOpModeStatusLettersAreEvccLetters: every mapped mode must produce one of
// the three letters evcc understands. StatusError is not listed separately: it
// is wire-identical to StatusConnected, see status.go.
func TestOpModeStatusLettersAreEvccLetters(t *testing.T) {
	for mode := ChargerOpMode(-5); mode <= 200; mode++ {
		got, _ := MapOpMode(mode)
		switch got.Status {
		case StatusNotConnected, StatusConnected, StatusCharging:
		default:
			t.Fatalf("MapOpMode(%d).Status = %q, which is not an evcc status letter", mode, got.Status)
		}
	}
}
