package bridge

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// MaxChargingCurrentA is the upper sanity bound for the maxcurrent topic.
// Anything above this is a unit mix-up (watts sent to an ampere topic), not
// a plausible AC charging current.
const MaxChargingCurrentA = 80

// ParseEnablePayload reads the payload of the set/enable topic.
// "on"/"off" are accepted next to the Go boolean spellings because that is what
// generic MQTT dashboards send.
func ParseEnablePayload(payload string) (bool, error) {
	raw := strings.TrimSpace(payload)
	switch strings.ToLower(raw) {
	case "on":
		return true, nil
	case "off":
		return false, nil
	}
	value, err := strconv.ParseBool(raw)
	if err != nil {
		return false, fmt.Errorf("enable payload %q is not a boolean: %w", payload, err)
	}
	return value, nil
}

// ParseMaxCurrentPayload reads and validates the payload of the
// set/maxcurrent topic, in amperes.
func ParseMaxCurrentPayload(payload string) (float64, error) {
	value, err := strconv.ParseFloat(strings.TrimSpace(payload), 64)
	if err != nil {
		return 0, fmt.Errorf("maxcurrent payload %q is not a number: %w", payload, err)
	}
	if err := ValidateMaxCurrent(value); err != nil {
		return 0, err
	}
	return value, nil
}

// ValidateMaxCurrent rejects current limits that must never reach the charger.
// 0 A is rejected on purpose: stopping a charge session is done via
// set/enable, and a 0 A limit would leave the session running while the
// vehicle silently gets nothing.
func ValidateMaxCurrent(amps float64) error {
	if math.IsNaN(amps) || math.IsInf(amps, 0) {
		return fmt.Errorf("max current %v is not a finite value", amps)
	}
	if amps <= 0 {
		return fmt.Errorf("max current %g A must be > 0, use %s to stop charging", amps, TopicSetEnable)
	}
	if amps > MaxChargingCurrentA {
		return fmt.Errorf("max current %g A exceeds the plausible limit of %d A", amps, MaxChargingCurrentA)
	}
	return nil
}
