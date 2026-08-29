package config

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/jsoika/easee2mqtt/src/bridge"
)

// Defaults of the Easee cloud backend. The three timing values are not guesses:
// they are the ones nordicopen/pyeasee and nordicopen/easee_hass have been
// running against the Easee cloud for years.
const (
	// DefaultEaseeMinCurrentA is the lowest current an AC charging session can
	// use per IEC 61851.
	DefaultEaseeMinCurrentA = 6
	// DefaultEaseeWriteInterval is the shortest gap between two current writes.
	// A solar controller adjusts every few seconds while the charger needs far
	// less; every avoided write is rate limit budget kept for the ones that
	// matter.
	DefaultEaseeWriteInterval = 5 * time.Second
	// DefaultEaseeCurrentStepA is the change below which a new setpoint is not
	// worth a write. 0.5 A is well under what a vehicle reacts to.
	DefaultEaseeCurrentStepA = 0.5
	// DefaultEaseeStaleAfter is how long the stream may stay silent before the
	// state counts as outdated. This is the fast signal, see EaseeOfflineDelay
	// for the slow one.
	//
	// The stream only carries an observation when something changes, so a
	// charger that is idle or between charging sessions can legitimately go
	// quiet for minutes at a time without anything being wrong — the connection
	// itself is tracked separately (StreamConnected) and reacts immediately to
	// a real drop. 5 minutes produced false positives every 15-20 minutes on a
	// perfectly healthy connection in practice; evcc's own native Easee driver
	// uses 20 minutes for the equivalent signal, which this now matches.
	DefaultEaseeStaleAfter = 20 * time.Minute
	// DefaultEaseeOfflineDelay is how old the charger's own latestPulse may get
	// before it counts as offline. Ported from
	// easee_hass/controller.py: OFFLINE_DELAY — the charger pulses slowly and a
	// shorter threshold produces false alarms.
	DefaultEaseeOfflineDelay = 17 * time.Minute
	// DefaultEaseeCurrentTTL is how long the charger keeps a dynamic current
	// setpoint before falling back on its own — the dead man's switch described
	// under EASEE_CURRENT_TTL in docs/DESIGN.md.
	DefaultEaseeCurrentTTL = 30 * time.Minute
)

// loadEasee reads the settings of the Easee cloud backend.
func loadEasee(cfg *Config) error {
	cfg.EaseeUsername = strings.TrimSpace(os.Getenv("EASEE_USERNAME"))
	if cfg.EaseeUsername == "" {
		return fmt.Errorf("EASEE_USERNAME must be set to the login of your Easee account")
	}

	password, err := loadSecret("EASEE_PASSWORD", "EASEE_PASSWORD_FILE")
	if err != nil {
		return err
	}
	if password == "" {
		return fmt.Errorf("EASEE_PASSWORD or EASEE_PASSWORD_FILE must be set; " +
			"these are your Easee *account* credentials with full access to every charger on the account")
	}
	cfg.EaseePassword = password

	// Optional: an empty list means every charger the account owns, which is
	// the common single-wallbox case.
	if cfg.EaseeChargerIDs, err = ParseChargerIDs(os.Getenv("EASEE_CHARGERS")); err != nil {
		return fmt.Errorf("EASEE_CHARGERS: %w", err)
	}

	if cfg.EaseeMinCurrentA, err = floatEnv("EASEE_MIN_CURRENT", DefaultEaseeMinCurrentA); err != nil {
		return err
	}
	if err := bridge.ValidateMaxCurrent(cfg.EaseeMinCurrentA); err != nil {
		return fmt.Errorf("EASEE_MIN_CURRENT: %w", err)
	}

	// No default: this is the rated current of the installation, and guessing
	// it high would charge at the installation maximum instead of on solar
	// surplus.
	rawMax := strings.TrimSpace(os.Getenv("EASEE_MAX_CURRENT"))
	if rawMax == "" {
		return fmt.Errorf("EASEE_MAX_CURRENT must be set to the rated current of your installation in A " +
			"(the fuse of the supply line, e.g. 16 for a typical 11 kW installation) — " +
			"not the maximum of the wallbox, and there is no default for it")
	}
	if cfg.EaseeMaxCurrentA, err = floatEnv("EASEE_MAX_CURRENT", 0); err != nil {
		return err
	}
	if err := bridge.ValidateMaxCurrent(cfg.EaseeMaxCurrentA); err != nil {
		return fmt.Errorf("EASEE_MAX_CURRENT: %w", err)
	}
	if cfg.EaseeMinCurrentA > cfg.EaseeMaxCurrentA {
		return fmt.Errorf("EASEE_MIN_CURRENT (%g A) is above EASEE_MAX_CURRENT (%g A), which leaves no usable range",
			cfg.EaseeMinCurrentA, cfg.EaseeMaxCurrentA)
	}

	if cfg.EaseeWriteInterval, err = durationEnv("EASEE_WRITE_INTERVAL", DefaultEaseeWriteInterval); err != nil {
		return err
	}
	if cfg.EaseeWriteInterval < 0 {
		return fmt.Errorf("EASEE_WRITE_INTERVAL: %s must not be negative, use 0 to write every setpoint", cfg.EaseeWriteInterval)
	}

	if cfg.EaseeCurrentStepA, err = floatEnv("EASEE_CURRENT_STEP", DefaultEaseeCurrentStepA); err != nil {
		return err
	}
	if cfg.EaseeCurrentStepA < 0 {
		return fmt.Errorf("EASEE_CURRENT_STEP: %g A must not be negative, use 0 to write every change", cfg.EaseeCurrentStepA)
	}

	if cfg.EaseeStaleAfter, err = durationEnv("EASEE_STALE_AFTER", DefaultEaseeStaleAfter); err != nil {
		return err
	}
	if cfg.EaseeStaleAfter <= 0 {
		return fmt.Errorf("EASEE_STALE_AFTER: %s must be > 0, otherwise the state is outdated the moment it arrives", cfg.EaseeStaleAfter)
	}

	if cfg.EaseeOfflineDelay, err = durationEnv("EASEE_OFFLINE_DELAY", DefaultEaseeOfflineDelay); err != nil {
		return err
	}
	if cfg.EaseeOfflineDelay <= 0 {
		return fmt.Errorf("EASEE_OFFLINE_DELAY: %s must be > 0; the charger pulses slowly, the documented value is %s",
			cfg.EaseeOfflineDelay, DefaultEaseeOfflineDelay)
	}

	if cfg.EaseeCurrentTTL, err = durationEnv("EASEE_CURRENT_TTL", DefaultEaseeCurrentTTL); err != nil {
		return err
	}
	if cfg.EaseeCurrentTTL < 0 {
		return fmt.Errorf("EASEE_CURRENT_TTL: %s must not be negative, use 0 for a setpoint without an expiry", cfg.EaseeCurrentTTL)
	}
	if cfg.EaseeCurrentTTL == 0 {
		// Not refused: some installations want the charger to keep the last
		// setpoint no matter what. It has to be a deliberate choice, though.
		cfg.EaseeCurrentTTLUnlimited = true
	}

	if cfg.EaseeStartCurrentWorkaround, err = boolEnv("EASEE_START_CURRENT_WORKAROUND", true); err != nil {
		return err
	}

	return nil
}

// loadSecret reads a credential from either the value variable or the file
// variable, and refuses to have both. Credentials never come from command line
// arguments: those are readable in the process list of the whole host.
func loadSecret(valueKey, fileKey string) (string, error) {
	value := os.Getenv(valueKey)
	path := strings.TrimSpace(os.Getenv(fileKey))

	if value != "" && path != "" {
		return "", fmt.Errorf("%s and %s are both set; use exactly one", valueKey, fileKey)
	}
	if path == "" {
		return value, nil
	}

	content, err := os.ReadFile(path)
	if err != nil {
		// The path is part of the message, the content never is.
		return "", fmt.Errorf("%s: read %s: %w", fileKey, path, err)
	}
	// A file written with an editor ends in a newline that is not part of the
	// secret.
	secret := strings.TrimRight(string(content), "\r\n")
	if secret == "" {
		return "", fmt.Errorf("%s: %s is empty", fileKey, path)
	}
	return secret, nil
}

// ParseChargerIDs splits the comma separated Easee charger list. May be empty,
// which means "every charger of the account".
func ParseChargerIDs(raw string) ([]string, error) {
	var ids []string
	seen := make(map[string]bool)
	for _, field := range strings.Split(raw, ",") {
		id := strings.TrimSpace(field)
		if id == "" {
			continue
		}
		if strings.ContainsAny(id, "/+#") {
			return nil, fmt.Errorf("charger id %q must not contain MQTT topic characters (/, +, #)", id)
		}
		if seen[id] {
			return nil, fmt.Errorf("charger id %q is listed twice", id)
		}
		seen[id] = true
		ids = append(ids, id)
	}
	return ids, nil
}
