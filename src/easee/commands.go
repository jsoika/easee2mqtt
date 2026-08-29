package easee

import (
	"context"
	"fmt"
)

// Command endpoints. Setting the current goes through the command endpoint, not
// through /settings: the command form takes a time to live, which is what makes
// a dead bridge fall back to a safe state instead of leaving a setpoint stuck
// forever (nordicopen/pyeasee, charger.py: set_dynamic_charger_current).
const (
	commandSetDynamicCurrent = "commands/set_dynamic_charger_current"
	commandResumeCharging    = "commands/resume_charging"
	commandPauseCharging     = "commands/pause_charging"
)

// dynamicCurrentCommand is the body of set_dynamic_charger_current. Minutes is
// the time to live: after it, the charger drops the setpoint on its own. Zero
// means no expiry.
type dynamicCurrentCommand struct {
	Amps    float64 `json:"amps"`
	Minutes int     `json:"minutes"`
}

// sendDynamicCurrent asks the charger to charge at the given current for the
// given number of minutes.
//
// A successful HTTP call means the cloud accepted the command, not that the
// charger applied it. The confirmation arrives asynchronously over the stream —
// as a CommandResponse, or as observation 48 — which is why the maxcurrent topic
// is written from the observation and not from here.
func (c *Client) sendDynamicCurrent(ctx context.Context, chargerID string, amps float64, ttlMinutes int) error {
	path, err := chargerPath(chargerID, commandSetDynamicCurrent)
	if err != nil {
		return fmt.Errorf("set current: %w", err)
	}
	if ttlMinutes < 0 {
		return fmt.Errorf("set current: time to live %d minutes must not be negative", ttlMinutes)
	}

	body := dynamicCurrentCommand{Amps: amps, Minutes: ttlMinutes}
	if err := c.post(ctx, path, body, nil); err != nil {
		return fmt.Errorf("set current %g A on %s: %w", amps, chargerID, err)
	}
	return nil
}

func (c *Client) resumeCharging(ctx context.Context, chargerID string) error {
	return c.simpleCommand(ctx, chargerID, commandResumeCharging, "resume charging")
}

// pauseCharging stops the delivery without unplugging the vehicle.
func (c *Client) pauseCharging(ctx context.Context, chargerID string) error {
	return c.simpleCommand(ctx, chargerID, commandPauseCharging, "pause charging")
}

func (c *Client) simpleCommand(ctx context.Context, chargerID, command, what string) error {
	path, err := chargerPath(chargerID, command)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if err := c.post(ctx, path, nil, nil); err != nil {
		return fmt.Errorf("%s on %s: %w", what, chargerID, err)
	}
	return nil
}
