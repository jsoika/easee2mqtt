package easee

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/jsoika/easee2mqtt/src/bridge"
)

// chargerRuntime is the volatile state of one charger. Nothing here is
// persisted: after a restart it is rebuilt from the REST state and the stream.
type chargerRuntime struct {
	mu sync.Mutex

	// published mirrors what the publisher has been told. It is kept because
	// bridge.MapObservation needs the previous phase values: a message about L2
	// would otherwise blank L1 and L3.
	published bridge.State

	// chargerMaxA is the hardware ceiling from observation 47, 0 while unknown.
	chargerMaxA float64

	// desiredA is the setpoint the controller last asked for. It survives an
	// offline charger, so the value can be re-applied without the controller
	// writing again.
	desiredA    float64
	haveDesired bool

	// desiredEnabled is what SetEnabled was last asked for. The renewal loop
	// checks it so that keeping the current dead man's switch alive does not
	// also resume a session the controller told the charger to pause: Easee's
	// cloud has been observed to un-pause a charger on receiving a fresh
	// set_dynamic_charger_current, so the renewal must skip a charger that is
	// meant to be off.
	desiredEnabled bool

	// lastWrittenA / lastWriteAt are what the coalescing in
	// bridge.PlanCurrentWrite decides on.
	lastWrittenA    float64
	haveLastWritten bool
	lastWriteAt     time.Time
	// writePending marks that a deferred write is already scheduled, so a burst
	// of setpoints produces one timer and not a hundred.
	writePending bool

	// latestPulse is the charger's own sign of life, from the REST state. The
	// charger pulses slowly, so this is the slow offline signal — the stream
	// silence is the fast one.
	latestPulse time.Time
	// offline records what was last concluded from the pulse, so the transition
	// is logged once instead of on every check.
	offline bool
	// charging is the last operating mode's verdict, used by the start current
	// workaround to tell a fresh start from an ongoing session.
	charging bool
}

// runtime returns the runtime state of a charger, creating it on first use.
func (b *Backend) runtime(chargerID string) *chargerRuntime {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.runtimes == nil {
		b.runtimes = make(map[string]*chargerRuntime)
	}
	if existing, ok := b.runtimes[chargerID]; ok {
		return existing
	}
	created := &chargerRuntime{}
	b.runtimes[chargerID] = created
	return created
}

// onProductUpdate handles one observation from the stream.
func (b *Backend) onProductUpdate(update productUpdate) {
	if _, err := b.charger(update.MID); err != nil {
		// Never guessed at: the account may own chargers this bridge does not
		// serve, and writing their values into somebody else's topics would be
		// worse than dropping them.
		b.log.Debug("dropping stream message for an unknown charger",
			"charger", update.MID, "observation", update.ID)
		return
	}

	value, err := bridge.ConvertStreamValue(bridge.ObservationDataType(update.DataType), update.Value)
	if err != nil {
		b.log.Warn("undecodable stream value",
			"charger", update.MID, "observation", update.ID, "data_type", update.DataType, "error", err)
		return
	}

	b.applyObservation(bridge.Observation{
		ChargerID: update.MID,
		ID:        update.ID,
		Value:     value,
		Timestamp: update.Timestamp,
	})
}

// applyObservation maps one observation and reports what it changed.
func (b *Backend) applyObservation(obs bridge.Observation) {
	runtime := b.runtime(obs.ChargerID)

	runtime.mu.Lock()
	previous := runtime.published
	runtime.mu.Unlock()

	result, err := bridge.MapObservation(obs, previous)
	if err != nil {
		b.log.Warn("could not map an observation",
			"charger", obs.ChargerID, "observation", obs.ID, "error", err)
	}
	if !result.Handled {
		b.log.Debug("ignoring an observation this bridge has no rule for",
			"charger", obs.ChargerID, "observation", obs.ID)
		return
	}

	if result.MaxChargerCurrentA != nil {
		runtime.mu.Lock()
		runtime.chargerMaxA = *result.MaxChargerCurrentA
		runtime.mu.Unlock()
		b.log.Info("charger reported its current ceiling",
			"charger", obs.ChargerID, "max_charger_current", *result.MaxChargerCurrentA)
	}
	if result.Diagnostic != "" {
		// The reason a charger delivers nothing belongs in the log in plain
		// text; the status letter alone cannot carry it.
		b.log.Warn("charger diagnostic", "charger", obs.ChargerID, "detail", result.Diagnostic)
	}

	if update := result.Update; len(update.Payloads()) > 0 {
		if update.Enabled != nil {
			runtime.mu.Lock()
			runtime.charging = *update.Enabled
			runtime.mu.Unlock()
		}
		b.publish(obs.ChargerID, update.WithUpdatedAt(observationTime(obs)))
	}
}

// observationTime prefers the charger's own timestamp and falls back to now for
// a message that did not carry one.
func observationTime(obs bridge.Observation) time.Time {
	if obs.Timestamp.IsZero() {
		return time.Now()
	}
	return obs.Timestamp
}

// publish merges an update into the local mirror and hands it up.
func (b *Backend) publish(chargerID string, update bridge.State) {
	runtime := b.runtime(chargerID)

	runtime.mu.Lock()
	runtime.published = bridge.MergeState(runtime.published, update)
	runtime.mu.Unlock()

	b.report(chargerID, update)
}

// onCommandResponse logs how the charger answered a command.
//
// Commands are acknowledged asynchronously over the stream, so this is where a
// refused command becomes visible — an HTTP 200 only means the cloud took the
// request, not that the charger did anything with it.
func (b *Backend) onCommandResponse(response commandResponse) {
	if response.WasAccepted {
		b.log.Debug("charger accepted a command",
			"charger", response.SerialNumber, "command", response.ID)
		return
	}
	b.log.Warn("charger refused a command",
		"charger", response.SerialNumber,
		"command", response.ID,
		"result", response.ResultCode)
}

// chargerStateResponse is the subset of GET /api/chargers/{id}/state this bridge
// reads. The REST field names differ from the stream observation names
// ("inVoltageT2T3" against "inVoltT2T3"), so they are spelled out here.
type chargerStateResponse struct {
	ChargerOpMode         int       `json:"chargerOpMode"`
	TotalPower            float64   `json:"totalPower"`
	SessionEnergy         float64   `json:"sessionEnergy"`
	DynamicChargerCurrent float64   `json:"dynamicChargerCurrent"`
	MaxChargerCurrent     float64   `json:"maxChargerCurrent"`
	LatestPulse           time.Time `json:"latestPulse"`
	IsOnline              bool      `json:"isOnline"`

	InCurrentT3 float64 `json:"inCurrentT3"`
	InCurrentT4 float64 `json:"inCurrentT4"`
	InCurrentT5 float64 `json:"inCurrentT5"`

	InVoltageT2T3 float64 `json:"inVoltageT2T3"`
	InVoltageT2T4 float64 `json:"inVoltageT2T4"`
	InVoltageT2T5 float64 `json:"inVoltageT2T5"`
}

// refresh fetches the full state of one charger over REST.
//
// It runs at start and after every stream (re)connect. The stream only reports
// changes, so without this the topics would stay empty until the charger next
// changes something — which, for a car plugged in overnight, is hours.
func (b *Backend) refresh(ctx context.Context, chargerID string) error {
	path, err := chargerPath(chargerID, "state")
	if err != nil {
		return fmt.Errorf("refresh state: %w", err)
	}

	var response chargerStateResponse
	if err := b.client.get(ctx, path, &response); err != nil {
		return fmt.Errorf("refresh state of %s: %w", chargerID, err)
	}

	mapping, err := bridge.MapOpMode(bridge.ChargerOpMode(response.ChargerOpMode))
	if err != nil {
		b.log.Warn("charger reported an unknown operating mode",
			"charger", chargerID, "op_mode", response.ChargerOpMode, "error", err)
	}
	if mapping.Fault {
		b.log.Warn("charger cannot charge", "charger", chargerID, "op_mode", mapping.Name)
	}

	state := bridge.State{
		CurrentsA: []float64{response.InCurrentT3, response.InCurrentT4, response.InCurrentT5},
		VoltagesV: []float64{response.InVoltageT2T3, response.InVoltageT2T4, response.InVoltageT2T5},
	}.
		WithStatus(mapping.Status).
		WithEnabled(mapping.Enabled).
		// totalPower is in kW, the topic is in W.
		WithPowerW(response.TotalPower * 1000).
		WithEnergyKWh(response.SessionEnergy).
		WithMaxCurrentA(response.DynamicChargerCurrent).
		WithAvailable(response.IsOnline).
		WithUpdatedAt(time.Now())

	runtime := b.runtime(chargerID)
	runtime.mu.Lock()
	if response.MaxChargerCurrent > 0 {
		runtime.chargerMaxA = response.MaxChargerCurrent
	}
	runtime.latestPulse = response.LatestPulse
	runtime.charging = mapping.Enabled
	runtime.mu.Unlock()

	b.publish(chargerID, state)
	return nil
}

// refreshAll refreshes every served charger. A charger that cannot be read is
// logged and skipped: one unreachable charger must not keep the others from
// being updated.
func (b *Backend) refreshAll(ctx context.Context) {
	for _, chargerID := range b.chargerIDs() {
		if err := b.refresh(ctx, chargerID); err != nil {
			b.log.Warn("could not refresh charger state", "charger", chargerID, "error", err)
		}
	}
}

// refreshLoop reruns refreshAll on a fixed interval for as long as ctx lives,
// so the slow offline signal in AssessFreshness keeps advancing even on a
// stream connection that never drops.
func (b *Backend) refreshLoop(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			b.refreshAll(ctx)
		}
	}
}
