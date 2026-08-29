package bridge

import "fmt"

// ChargerOpMode is observation 109 of an Easee charger, the single value that
// says what the charger is doing.
//
// The table below is ported from nordicopen/pyeasee, charger.py: STATUS. The six
// modes most descriptions mention are not all of them: the 100-range carries the
// states where the charger is deliberately holding back — load balancing, a
// scheduled start, an equalizer — and the 150-range carries the faults. A
// mapping built on the six alone reports "cannot charge" for a charger that is
// simply waiting its turn.
type ChargerOpMode int

const (
	OpModeOffline               ChargerOpMode = 0
	OpModeDisconnected          ChargerOpMode = 1
	OpModeAwaitingStart         ChargerOpMode = 2
	OpModeCharging              ChargerOpMode = 3
	OpModeCompleted             ChargerOpMode = 4
	OpModeError                 ChargerOpMode = 5
	OpModeReadyToCharge         ChargerOpMode = 6
	OpModeAwaitingAuthorization ChargerOpMode = 7
	OpModeDeAuthorizing         ChargerOpMode = 8

	OpModeOfflineExtended        ChargerOpMode = 102
	OpModeAwaitingLoadBalancing  ChargerOpMode = 103
	OpModeAwaitingSmartStart     ChargerOpMode = 105
	OpModeAwaitingScheduledStart ChargerOpMode = 106
	OpModePausedDueToEqualizer   ChargerOpMode = 108

	// opModeFaultFirst..opModeFaultLast is the range Easee uses for hardware
	// faults, the PEN conductor fault among them. Easee does not publish a name
	// per code, so the plain text below names the range and the log carries the
	// raw code next to it.
	opModeFaultFirst ChargerOpMode = 157
	opModeFaultLast  ChargerOpMode = 161
)

// opModeInfo is what one operating mode means for the topics.
type opModeInfo struct {
	// Name is the Easee name, for the log.
	Name string
	// Status is the evcc status letter.
	Status ChargerStatus
	// Enabled is whether charging is permitted right now. It follows the mode
	// the charger reports, never the last value a controller asked for: a
	// charger paused by its own load balancing is not enabled, however recently
	// somebody wrote true.
	Enabled bool
	// Fault marks the modes that deserve a log entry rather than a silent F.
	Fault bool
}

// opModes is the full table. Modes not listed here are unknown to this bridge
// and handled by MapOpMode's default.
var opModes = map[ChargerOpMode]opModeInfo{
	// Nothing plugged in.
	OpModeDisconnected: {Name: "DISCONNECTED", Status: StatusNotConnected},

	// Vehicle present, energy flowing.
	OpModeCharging: {Name: "CHARGING", Status: StatusCharging, Enabled: true},

	// Vehicle present, no energy flowing. Ready and completed count as enabled:
	// the charger would deliver if the car asked. Everything else in this group
	// is a charger that is holding back, which is exactly "not enabled".
	OpModeReadyToCharge:          {Name: "READY_TO_CHARGE", Status: StatusConnected, Enabled: true},
	OpModeCompleted:              {Name: "COMPLETED", Status: StatusConnected, Enabled: true},
	OpModeAwaitingStart:          {Name: "AWAITING_START", Status: StatusConnected},
	OpModeAwaitingAuthorization:  {Name: "AWAITING_AUTHORIZATION", Status: StatusConnected},
	OpModeDeAuthorizing:          {Name: "DE_AUTHORIZING", Status: StatusConnected},
	OpModeAwaitingLoadBalancing:  {Name: "AWAITING_LOAD_BALANCING", Status: StatusConnected},
	OpModeAwaitingSmartStart:     {Name: "AWAITING_SMART_START", Status: StatusConnected},
	OpModeAwaitingScheduledStart: {Name: "AWAITING_SCHEDULED_START", Status: StatusConnected},
	OpModePausedDueToEqualizer:   {Name: "PAUSED_DUE_TO_EQUALIZER", Status: StatusConnected},

	// Cannot charge. StatusError is the wire value "B", see its doc comment.
	OpModeOffline:         {Name: "OFFLINE", Status: StatusError, Fault: true},
	OpModeOfflineExtended: {Name: "OFFLINE", Status: StatusError, Fault: true},
	OpModeError:           {Name: "ERROR", Status: StatusError, Fault: true},
}

// OpModeMapping is what one operating mode means for the published state.
type OpModeMapping struct {
	// Name is the Easee name of the mode, or a description of the fault range.
	Name string
	// Status and Enabled are what goes on the topics.
	Status  ChargerStatus
	Enabled bool
	// Fault marks a mode worth a log entry: a charger that cannot charge should
	// not be something an operator has to infer from a status letter.
	Fault bool
}

// MapOpMode translates observation 109 into the published status and enabled
// state.
//
// An unknown mode yields StatusError together with an error, so the caller can
// log the raw value. Reporting A (not connected) or C (charging) for a mode
// nobody has mapped would invite a controller to act on a session state that
// isn't real.
func MapOpMode(mode ChargerOpMode) (OpModeMapping, error) {
	if info, known := opModes[mode]; known {
		return OpModeMapping{
			Name:    info.Name,
			Status:  info.Status,
			Enabled: info.Enabled,
			Fault:   info.Fault,
		}, nil
	}

	if mode >= opModeFaultFirst && mode <= opModeFaultLast {
		return OpModeMapping{
			Name:   fmt.Sprintf("ERROR (Easee fault code %d, PEN fault and related hardware faults)", int(mode)),
			Status: StatusError,
			Fault:  true,
		}, nil
	}

	return OpModeMapping{
		Name:   fmt.Sprintf("UNKNOWN (%d)", int(mode)),
		Status: StatusError,
		Fault:  true,
	}, fmt.Errorf("unknown Easee charger operating mode %d", int(mode))
}
