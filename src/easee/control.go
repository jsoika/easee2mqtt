package easee

import (
	"context"
	"fmt"
	"time"

	"github.com/jsoika/easee2mqtt/src/bridge"
)

// SetEnabled starts or stops charging.
//
// The cloud has a command for exactly this, so there is no transaction to
// track: resume and pause are idempotent and may be sent whenever a
// controller asks.
func (b *Backend) SetEnabled(chargerID string, on bool) error {
	if _, err := b.charger(chargerID); err != nil {
		return err
	}
	ctx := b.context()

	runtime := b.runtime(chargerID)
	runtime.mu.Lock()
	runtime.desiredEnabled = on
	runtime.mu.Unlock()

	if !on {
		if err := b.client.pauseCharging(ctx, chargerID); err != nil {
			return err
		}
		b.log.Info("pausing charging", "charger", chargerID)
		return nil
	}

	// The start current goes out before the resume: a charger that starts at
	// 6 A sits idle for about five minutes first, so the setpoint has to be
	// raised before the session begins, not after.
	b.applyStartCurrent(ctx, chargerID)

	if err := b.client.resumeCharging(ctx, chargerID); err != nil {
		return err
	}
	b.log.Info("resuming charging", "charger", chargerID)
	return nil
}

// applyStartCurrent raises the setpoint over the firmware's slow-start threshold
// if the workaround is switched on and the controller asked for less.
//
// A failure here is logged, not returned: the session should still start, it
// will simply take the firmware's five minutes to do so.
func (b *Backend) applyStartCurrent(ctx context.Context, chargerID string) {
	runtime := b.runtime(chargerID)
	runtime.mu.Lock()
	desired := runtime.desiredA
	haveDesired := runtime.haveDesired
	charging := runtime.charging
	runtime.mu.Unlock()

	if !haveDesired || charging {
		return
	}
	amps, applied := bridge.StartCurrent(desired, b.cfg.EaseeStartCurrentWorkaround)
	if !applied {
		return
	}

	b.log.Info("raising the current for the session start, the firmware delays a 6 A start by minutes",
		"charger", chargerID, "requested", desired, "start_current", amps)
	if err := b.writeCurrent(ctx, chargerID, amps); err != nil {
		b.log.Warn("could not apply the start current, the session may take minutes to begin",
			"charger", chargerID, "error", err)
	}
}

// SetMaxCurrent stores the requested limit and applies it as the write budget
// allows. Storing comes first: a limit written while the charger is offline has
// to survive until it is back.
func (b *Backend) SetMaxCurrent(chargerID string, amps float64) error {
	if _, err := b.charger(chargerID); err != nil {
		return err
	}
	if err := bridge.ValidateMaxCurrent(amps); err != nil {
		return fmt.Errorf("maxcurrent: %w", err)
	}

	runtime := b.runtime(chargerID)
	runtime.mu.Lock()
	runtime.desiredA = amps
	runtime.haveDesired = true
	runtime.mu.Unlock()

	b.applyCurrent(chargerID, false)
	return nil
}

// applyCurrent sends the stored setpoint if bridge.PlanCurrentWrite allows it,
// and otherwise arms a single timer to try again.
//
// The timer deliberately does not carry a value with it. By the time it fires, a
// controller regulating on solar surplus has produced several newer setpoints;
// writing the one that was current when the timer was armed would drive the
// charger to a value nobody wants any more. Only one timer is ever in flight, so
// a burst of a hundred setpoints costs one.
func (b *Backend) applyCurrent(chargerID string, force bool) {
	runtime := b.runtime(chargerID)

	runtime.mu.Lock()
	if !runtime.haveDesired {
		runtime.mu.Unlock()
		return
	}
	request := bridge.CurrentWriteRequest{
		DesiredA:        runtime.desiredA,
		MinA:            b.cfg.EaseeMinCurrentA,
		MaxA:            b.cfg.EaseeMaxCurrentA,
		ChargerMaxA:     runtime.chargerMaxA,
		LastWrittenA:    runtime.lastWrittenA,
		HaveLastWritten: runtime.haveLastWritten,
		LastWriteAt:     runtime.lastWriteAt,
		Now:             time.Now(),
		MinInterval:     b.cfg.EaseeWriteInterval,
		StepA:           b.cfg.EaseeCurrentStepA,
		Force:           force,
	}
	pending := runtime.writePending
	runtime.mu.Unlock()

	plan, err := bridge.PlanCurrentWrite(request)
	if err != nil {
		b.log.Error("could not plan a current write", "charger", chargerID, "error", err)
		return
	}
	if plan.Clamped {
		b.log.Info("current setpoint clamped to what the installation allows",
			"charger", chargerID, "requested", request.DesiredA, "applied", plan.AmpsA)
	}

	switch plan.Action {
	case bridge.CurrentWriteSkip:
		b.log.Debug("current setpoint not written", "charger", chargerID, "reason", plan.Reason)

	case bridge.CurrentWriteDefer:
		if pending {
			// A timer is already running; it will pick up whatever the setpoint
			// is by then.
			return
		}
		runtime.mu.Lock()
		runtime.writePending = true
		runtime.mu.Unlock()

		b.log.Debug("current setpoint deferred", "charger", chargerID, "wait", plan.Wait.String(), "reason", plan.Reason)
		time.AfterFunc(plan.Wait, func() {
			runtime.mu.Lock()
			runtime.writePending = false
			runtime.mu.Unlock()
			b.applyCurrent(chargerID, force)
		})

	case bridge.CurrentWriteNow:
		if err := b.writeCurrent(b.context(), chargerID, plan.AmpsA); err != nil {
			b.log.Error("could not set the charging current", "charger", chargerID, "amps", plan.AmpsA, "error", err)
			return
		}
		b.log.Info("charging current set", "charger", chargerID, "amps", plan.AmpsA, "reason", plan.Reason)
	}
}

// writeCurrent sends one setpoint and records it for the coalescing.
//
// The maxcurrent topic is deliberately not written here: it reports what the
// charger confirmed through observation 48, not what the bridge asked for. The
// two differ whenever a command is refused, and a topic showing the wish rather
// than the fact is how a controller ends up regulating into the void.
func (b *Backend) writeCurrent(ctx context.Context, chargerID string, amps float64) error {
	ttl := ttlMinutes(b.cfg.EaseeCurrentTTL)
	if err := b.client.sendDynamicCurrent(ctx, chargerID, amps, ttl); err != nil {
		return err
	}

	runtime := b.runtime(chargerID)
	runtime.mu.Lock()
	runtime.lastWrittenA = amps
	runtime.haveLastWritten = true
	runtime.lastWriteAt = time.Now()
	runtime.mu.Unlock()
	return nil
}

// ttlMinutes converts the configured time to live into the whole minutes the
// command takes. A configured value below a minute would round to zero, which
// the API reads as "no expiry" — the opposite of what was asked for, so it is
// rounded up instead.
func ttlMinutes(ttl time.Duration) int {
	if ttl <= 0 {
		return 0
	}
	minutes := int(ttl / time.Minute)
	if ttl%time.Minute != 0 {
		minutes++
	}
	return minutes
}

// renewSetpoints rewrites the current setpoint of every charger before its time
// to live runs out.
//
// This is the other half of the dead man's switch: the charger drops the
// setpoint when it expires, which is what protects it from a bridge that died,
// but a bridge that is alive has to keep saying so.
//
// A charger that was told to pause is skipped: renewing its current setpoint
// serves no purpose while it should not be charging, and doing it anyway has
// been observed to make Easee's cloud resume a paused session on its own.
func (b *Backend) renewSetpoints() {
	for _, chargerID := range b.chargerIDs() {
		runtime := b.runtime(chargerID)
		runtime.mu.Lock()
		haveDesired := runtime.haveDesired
		desiredEnabled := runtime.desiredEnabled
		runtime.mu.Unlock()

		if !haveDesired || !desiredEnabled {
			continue
		}
		b.applyCurrent(chargerID, true)
	}
}

// renewInterval is how often the setpoints are rewritten: half the time to live,
// so a single failed renewal does not let it expire.
func renewInterval(ttl time.Duration) time.Duration {
	return ttl / 2
}
