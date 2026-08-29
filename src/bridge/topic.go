package bridge

import (
	"fmt"
	"strings"
)

// TopicPrefix is the default root of the topic tree. It is the default value of
// the MQTT_TOPIC_PREFIX setting; the topic functions take the prefix in use as a
// parameter, so nothing here depends on mutable package state.
const TopicPrefix = "easee2mqtt"

// Topic suffixes below <prefix>/<cp_id>/.
const (
	TopicStatus    = "status"
	TopicEnabled   = "enabled"
	TopicPower     = "power"
	TopicEnergy    = "energy"
	TopicAvailable = "available"
	// TopicMaxCurrent mirrors the current limit the bridge has remembered. It
	// exists so a restarted bridge can read its own limit back from the broker;
	// controllers write to TopicSetMaxCurrent instead.
	TopicMaxCurrent = "maxcurrent"
	// TopicCurrents and TopicVoltages are the roots of the per phase topics,
	// e.g. "currents/l1". Only backends that measure per phase publish them.
	TopicCurrents      = "currents"
	TopicVoltages      = "voltages"
	TopicSetEnable     = "set/enable"
	TopicSetMaxCurrent = "set/maxcurrent"
)

// ValidateTopicPrefix rejects prefixes that would produce unusable topics.
//
// A leading or trailing slash creates an empty topic level, and the wildcards
// '+' and '#' are only valid in subscriptions — publishing to them is a protocol
// error that brokers answer by closing the connection.
func ValidateTopicPrefix(prefix string) error {
	if prefix == "" {
		return fmt.Errorf("topic prefix must not be empty")
	}
	if strings.HasPrefix(prefix, "/") || strings.HasSuffix(prefix, "/") {
		return fmt.Errorf("topic prefix %q must not start or end with '/'", prefix)
	}
	if strings.ContainsAny(prefix, "+#") {
		return fmt.Errorf("topic prefix %q must not contain the MQTT wildcards '+' or '#'", prefix)
	}
	return nil
}

// BuildTopic assembles the full topic for one charge point, e.g.
// BuildTopic("easee2mqtt", "cp-001", TopicStatus) == "easee2mqtt/cp-001/status".
// Every charge point gets its own namespace, so several wallboxes never collide.
func BuildTopic(prefix, chargePointID, suffix string) string {
	return prefix + "/" + chargePointID + "/" + suffix
}

// BuildCommandFilter is the single subscription that covers both command topics
// of one charge point.
func BuildCommandFilter(prefix, chargePointID string) string {
	return BuildTopic(prefix, chargePointID, "set/+")
}

// ParseCommandTopic splits a received command topic into charge point id and
// command suffix ("set/enable" or "set/maxcurrent").
//
// Topics that do not belong to this bridge produce an error instead of being
// guessed at — a wildcard subscription can deliver surprises.
func ParseCommandTopic(prefix, topic string) (chargePointID string, command string, err error) {
	if err := ValidateTopicPrefix(prefix); err != nil {
		return "", "", fmt.Errorf("parse command topic %q: %w", topic, err)
	}

	// The prefix may contain slashes itself, so it is cut off as a whole instead
	// of being compared level by level.
	rest, found := strings.CutPrefix(topic, prefix+"/")
	if !found {
		return "", "", fmt.Errorf("topic %q is not below the prefix %q", topic, prefix)
	}

	parts := strings.Split(rest, "/")
	if len(parts) != 3 || parts[0] == "" || parts[1] != "set" || parts[2] == "" {
		return "", "", fmt.Errorf("topic %q is not a %s/<cp_id>/set/<command> topic", topic, prefix)
	}

	command = parts[1] + "/" + parts[2]
	switch command {
	case TopicSetEnable, TopicSetMaxCurrent:
		return parts[0], command, nil
	default:
		return "", "", fmt.Errorf("unknown command topic %q", topic)
	}
}
