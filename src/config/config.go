// Package config reads and validates the runtime configuration from environment
// variables. Environment-only configuration keeps the container image free of
// config files and mounted volumes.
package config

import (
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/jsoika/easee2mqtt/src/bridge"
)

// Config is the fully validated runtime configuration.
type Config struct {
	// MQTTBroker is a paho broker URL, e.g. "tcp://192.168.1.10:1883".
	MQTTBroker string
	// MQTTUsername and MQTTPassword stay empty for anonymous brokers.
	MQTTUsername string
	MQTTPassword string
	// MQTTClientIDPrefix is combined with the charger id, because every
	// charger gets its own broker connection (see internal/mqtt).
	MQTTClientIDPrefix string
	// MQTTTopicPrefix is the root of the topic tree, below which every charger
	// gets its own namespace.
	MQTTTopicPrefix string
	// MQTTRepublishInterval periodically re-sends the known state of every
	// charger. Consumers such as evcc treat a value that has not arrived
	// within their timeout as outdated, and the state does not change for
	// hours during a steady charge. Zero switches the republish off.
	MQTTRepublishInterval time.Duration

	// EaseeUsername and EaseePassword are the credentials of the Easee *account*,
	// with full access to every charger on it — Easee has no device scoped token
	// for home owners. The password is only ever held in memory.
	EaseeUsername string
	EaseePassword string
	// EaseeChargerIDs restricts the bridge to these chargers. Empty means every
	// charger the account owns.
	EaseeChargerIDs []string
	// EaseeMinCurrentA and EaseeMaxCurrentA clamp every setpoint. The maximum
	// is the rated current of the installation, i.e. the fuse of the supply
	// line, not what the wallbox could do — there is no default, see loadEasee.
	EaseeMinCurrentA float64
	EaseeMaxCurrentA float64
	// EaseeWriteInterval is the shortest gap between two current writes, and
	// EaseeCurrentStepA the smallest change worth writing at all. Together they
	// keep a solar controller from spending the API rate limit on setpoints the
	// vehicle cannot tell apart.
	EaseeWriteInterval time.Duration
	EaseeCurrentStepA  float64
	// EaseeStaleAfter is how long the stream may stay silent before the state is
	// published as outdated; EaseeOfflineDelay is how old the charger's own
	// pulse may get before the charger counts as offline. Two separate signals
	// on purpose: a silent stream and a charger that has genuinely gone quiet
	// are different failures with different timescales, see docs/DESIGN.md
	// "Keeping the state fresh".
	EaseeStaleAfter   time.Duration
	EaseeOfflineDelay time.Duration
	// EaseeCurrentTTL is the expiry sent with every current setpoint, so a dead
	// bridge cannot leave a setpoint stuck forever. EaseeCurrentTTLUnlimited
	// records that the operator asked for no expiry at all.
	EaseeCurrentTTL          time.Duration
	EaseeCurrentTTLUnlimited bool
	// EaseeStartCurrentWorkaround starts a session above 6 A before regulating
	// down, working around an Easee firmware that delays a 6 A start by minutes.
	EaseeStartCurrentWorkaround bool

	// HealthListenAddr serves /healthz for the Docker healthcheck.
	HealthListenAddr string

	LogLevel slog.Level
}

// ChargerIDs are the chargers this configuration names. May be empty, which
// means the backend discovers them from the account.
func (c Config) ChargerIDs() []string {
	return c.EaseeChargerIDs
}

// Load reads the configuration from the process environment.
//
// Required: MQTT_BROKER, EASEE_USERNAME, EASEE_PASSWORD (or
// EASEE_PASSWORD_FILE), EASEE_MAX_CURRENT.
func Load() (Config, error) {
	cfg := Config{
		MQTTBroker:         os.Getenv("MQTT_BROKER"),
		MQTTUsername:       os.Getenv("MQTT_USERNAME"),
		MQTTPassword:       os.Getenv("MQTT_PASSWORD"),
		MQTTClientIDPrefix: envOrDefault("MQTT_CLIENT_ID_PREFIX", "easee2mqtt"),
		MQTTTopicPrefix:    envOrDefault("MQTT_TOPIC_PREFIX", bridge.TopicPrefix),
		HealthListenAddr:   envOrDefault("HEALTH_LISTEN_ADDR", ":8080"),
	}

	if cfg.MQTTBroker == "" {
		return Config{}, fmt.Errorf("MQTT_BROKER must be set (e.g. tcp://broker:1883)")
	}
	if err := bridge.ValidateTopicPrefix(cfg.MQTTTopicPrefix); err != nil {
		return Config{}, fmt.Errorf("MQTT_TOPIC_PREFIX: %w", err)
	}

	var err error
	if cfg.MQTTRepublishInterval, err = durationEnv("MQTT_REPUBLISH_INTERVAL", 15*time.Second); err != nil {
		return Config{}, err
	}
	if cfg.MQTTRepublishInterval < 0 {
		return Config{}, fmt.Errorf("MQTT_REPUBLISH_INTERVAL: %s must not be negative, use 0 to switch the republish off", cfg.MQTTRepublishInterval)
	}

	if cfg.LogLevel, err = ParseLogLevel(envOrDefault("LOG_LEVEL", "info")); err != nil {
		return Config{}, fmt.Errorf("LOG_LEVEL: %w", err)
	}

	if err := loadEasee(&cfg); err != nil {
		return Config{}, err
	}

	return cfg, nil
}

// ParseLogLevel maps the LOG_LEVEL value to a slog level.
func ParseLogLevel(raw string) (slog.Level, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "debug":
		return slog.LevelDebug, nil
	case "info":
		return slog.LevelInfo, nil
	case "warn", "warning":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	default:
		return 0, fmt.Errorf("unknown level %q, expected debug, info, warn or error", raw)
	}
}

func envOrDefault(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func boolEnv(key string, fallback bool) (bool, error) {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback, nil
	}
	v, err := strconv.ParseBool(raw)
	if err != nil {
		return false, fmt.Errorf("%s: %w (expected true or false)", key, err)
	}
	return v, nil
}

func durationEnv(key string, fallback time.Duration) (time.Duration, error) {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback, nil
	}
	v, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("%s: %w (expected a duration such as 15s or 1m)", key, err)
	}
	return v, nil
}

func floatEnv(key string, fallback float64) (float64, error) {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback, nil
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return 0, fmt.Errorf("%s: %w (expected a number such as 16 or 6.5)", key, err)
	}
	return v, nil
}
