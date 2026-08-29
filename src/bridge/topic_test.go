package bridge

import (
	"strings"
	"testing"
)

// Prefixes used across the topic tests: the default, a renamed single level one
// and a multi level one, which is where cutting the prefix as a whole matters.
const (
	defaultPrefix    = TopicPrefix
	renamedPrefix    = "wallbox"
	multiLevelPrefix = "home/chargers"
)

func TestValidateTopicPrefix(t *testing.T) {
	tests := []struct {
		name    string
		prefix  string
		wantErr bool
	}{
		{name: "default prefix", prefix: "easee2mqtt"},
		{name: "renamed single level prefix", prefix: "wallbox"},
		{name: "multi level prefix", prefix: "home/chargers"},
		{name: "three level prefix", prefix: "home/garage/chargers"},
		{name: "single character prefix", prefix: "a"},
		{name: "prefix with dash and underscore", prefix: "easee2mqtt-test_1"},
		{
			// MQTT permits zero length topic levels, so this is accepted. It is
			// unusual but not broken; noted in the test report.
			name:   "empty level inside the prefix is accepted",
			prefix: "home//chargers",
		},

		{name: "empty prefix", prefix: "", wantErr: true},
		{name: "leading slash creates an empty first level", prefix: "/easee2mqtt", wantErr: true},
		{name: "trailing slash creates an empty level", prefix: "easee2mqtt/", wantErr: true},
		{name: "slash only", prefix: "/", wantErr: true},
		{name: "leading and trailing slash", prefix: "/easee2mqtt/", wantErr: true},
		{name: "single level wildcard", prefix: "+", wantErr: true},
		{name: "single level wildcard inside", prefix: "home/+/chargers", wantErr: true},
		{name: "multi level wildcard", prefix: "#", wantErr: true},
		{name: "multi level wildcard at the end", prefix: "easee2mqtt/#", wantErr: true},
		{name: "wildcard character in a name", prefix: "ocpp+2mqtt", wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateTopicPrefix(tc.prefix)
			if tc.wantErr && err == nil {
				t.Errorf("ValidateTopicPrefix(%q) = nil, want error", tc.prefix)
			}
			if !tc.wantErr && err != nil {
				t.Errorf("ValidateTopicPrefix(%q) unexpected error: %v", tc.prefix, err)
			}
		})
	}
}

// TestValidateTopicPrefixAcceptsWhatBuildTopicNeeds: every accepted prefix has
// to produce a topic that a broker takes for publishing, i.e. no empty first or
// last level and no wildcard.
func TestValidateTopicPrefixAcceptsWhatBuildTopicNeeds(t *testing.T) {
	prefixes := []string{defaultPrefix, renamedPrefix, multiLevelPrefix, "a"}
	for _, prefix := range prefixes {
		if err := ValidateTopicPrefix(prefix); err != nil {
			t.Fatalf("ValidateTopicPrefix(%q): %v", prefix, err)
		}
		topic := BuildTopic(prefix, "cp-001", TopicStatus)
		if strings.HasPrefix(topic, "/") || strings.HasSuffix(topic, "/") {
			t.Errorf("BuildTopic(%q, ...) = %q, which has an empty first or last level", prefix, topic)
		}
		if strings.ContainsAny(topic, "+#") {
			t.Errorf("BuildTopic(%q, ...) = %q, which contains a wildcard", prefix, topic)
		}
	}
}

func TestBuildTopic(t *testing.T) {
	tests := []struct {
		name          string
		prefix        string
		chargePointID string
		suffix        string
		want          string
	}{
		{name: "required example", prefix: "easee2mqtt", chargePointID: "cp-001", suffix: "status", want: "easee2mqtt/cp-001/status"},
		{name: "status constant", prefix: defaultPrefix, chargePointID: "cp-001", suffix: TopicStatus, want: "easee2mqtt/cp-001/status"},
		{name: "enabled", prefix: defaultPrefix, chargePointID: "cp-001", suffix: TopicEnabled, want: "easee2mqtt/cp-001/enabled"},
		{name: "power", prefix: defaultPrefix, chargePointID: "cp-001", suffix: TopicPower, want: "easee2mqtt/cp-001/power"},
		{name: "energy", prefix: defaultPrefix, chargePointID: "cp-001", suffix: TopicEnergy, want: "easee2mqtt/cp-001/energy"},
		{name: "available", prefix: defaultPrefix, chargePointID: "cp-001", suffix: TopicAvailable, want: "easee2mqtt/cp-001/available"},
		{name: "maxcurrent mirror", prefix: defaultPrefix, chargePointID: "cp-001", suffix: TopicMaxCurrent, want: "easee2mqtt/cp-001/maxcurrent"},
		{name: "maxcurrent mirror with a renamed prefix", prefix: renamedPrefix, chargePointID: "cp-001", suffix: TopicMaxCurrent, want: "wallbox/cp-001/maxcurrent"},
		{name: "maxcurrent mirror with a multi level prefix", prefix: multiLevelPrefix, chargePointID: "EH123456", suffix: TopicMaxCurrent, want: "home/chargers/EH123456/maxcurrent"},
		{name: "set/enable is a two level suffix", prefix: defaultPrefix, chargePointID: "cp-001", suffix: TopicSetEnable, want: "easee2mqtt/cp-001/set/enable"},
		{name: "set/maxcurrent", prefix: defaultPrefix, chargePointID: "cp-001", suffix: TopicSetMaxCurrent, want: "easee2mqtt/cp-001/set/maxcurrent"},
		{
			// Easee uses the charger serial number as station id.
			name:          "Easee serial number as charge point id",
			prefix:        defaultPrefix,
			chargePointID: "EH123456",
			suffix:        TopicStatus,
			want:          "easee2mqtt/EH123456/status",
		},
		{name: "renamed prefix", prefix: renamedPrefix, chargePointID: "cp-001", suffix: TopicStatus, want: "wallbox/cp-001/status"},
		{name: "multi level prefix", prefix: multiLevelPrefix, chargePointID: "cp-001", suffix: TopicStatus, want: "home/chargers/cp-001/status"},
		{name: "multi level prefix with a command suffix", prefix: multiLevelPrefix, chargePointID: "EH123456", suffix: TopicSetMaxCurrent, want: "home/chargers/EH123456/set/maxcurrent"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := BuildTopic(tc.prefix, tc.chargePointID, tc.suffix)
			if got != tc.want {
				t.Errorf("BuildTopic(%q, %q, %q) = %q, want %q",
					tc.prefix, tc.chargePointID, tc.suffix, got, tc.want)
			}
		})
	}
}

// TestBuildTopicNamespacesAreDisjoint is the multi wallbox requirement: two
// charge points must never write into each other's topics, not even when one id
// is a prefix of the other.
func TestBuildTopicNamespacesAreDisjoint(t *testing.T) {
	pairs := [][2]string{
		{"cp-001", "cp-002"},
		{"cp-1", "cp-10"}, // prefix of the other
		{"EH123456", "EH1234567"},
		{"easee", "easee-2"},
	}
	suffixes := []string{TopicStatus, TopicEnabled, TopicPower, TopicEnergy, TopicAvailable,
		TopicMaxCurrent, TopicSetEnable, TopicSetMaxCurrent}
	prefixes := []string{defaultPrefix, multiLevelPrefix}

	for _, prefix := range prefixes {
		for _, pair := range pairs {
			first, second := pair[0], pair[1]
			nsFirst := BuildTopic(prefix, first, "")
			nsSecond := BuildTopic(prefix, second, "")
			if nsFirst == nsSecond {
				t.Fatalf("charge points %q and %q share the namespace %q", first, second, nsFirst)
			}
			if strings.HasPrefix(nsFirst, nsSecond) || strings.HasPrefix(nsSecond, nsFirst) {
				t.Errorf("namespaces %q and %q overlap, a wildcard subscription would cross them",
					nsFirst, nsSecond)
			}

			for _, suffix := range suffixes {
				if BuildTopic(prefix, first, suffix) == BuildTopic(prefix, second, suffix) {
					t.Errorf("BuildTopic produced the same topic for %q and %q", first, second)
				}
			}

			// The command subscription of one charge point must not swallow the
			// commands of the other: the parsed id decides who acts on a message.
			gotID, _, err := ParseCommandTopic(prefix, BuildTopic(prefix, second, TopicSetEnable))
			if err != nil {
				t.Fatalf("ParseCommandTopic(%q, %q): %v", prefix, second, err)
			}
			if gotID != second {
				t.Errorf("command topic of %q parsed as charge point %q", second, gotID)
			}
		}
	}
}

// TestBuildTopicPrefixesAreDisjoint: two bridge instances with different
// prefixes must not see each other's topics either.
func TestBuildTopicPrefixesAreDisjoint(t *testing.T) {
	pairs := [][2]string{
		{"easee2mqtt", "wallbox"},
		{"easee2mqtt", "easee2mqtt-test"}, // prefix of the other
		{"home/chargers", "home/chargers-test"},
		{"home/chargers", "home"},
	}

	for _, pair := range pairs {
		first, second := pair[0], pair[1]
		topicFirst := BuildTopic(first, "cp-001", TopicSetEnable)
		topicSecond := BuildTopic(second, "cp-001", TopicSetEnable)
		if topicFirst == topicSecond {
			t.Fatalf("prefixes %q and %q produce the same topic %q", first, second, topicFirst)
		}
		// A bridge running on one prefix must reject the other one's topics.
		if _, _, err := ParseCommandTopic(first, topicSecond); err == nil {
			t.Errorf("ParseCommandTopic(%q, %q) accepted a topic of the other prefix", first, topicSecond)
		}
		if _, _, err := ParseCommandTopic(second, topicFirst); err == nil {
			t.Errorf("ParseCommandTopic(%q, %q) accepted a topic of the other prefix", second, topicFirst)
		}
	}
}

func TestBuildCommandFilter(t *testing.T) {
	tests := []struct {
		prefix        string
		chargePointID string
		want          string
	}{
		{prefix: defaultPrefix, chargePointID: "cp-001", want: "easee2mqtt/cp-001/set/+"},
		{prefix: defaultPrefix, chargePointID: "EH123456", want: "easee2mqtt/EH123456/set/+"},
		{prefix: renamedPrefix, chargePointID: "cp-001", want: "wallbox/cp-001/set/+"},
		{prefix: multiLevelPrefix, chargePointID: "cp-001", want: "home/chargers/cp-001/set/+"},
	}
	for _, tc := range tests {
		if got := BuildCommandFilter(tc.prefix, tc.chargePointID); got != tc.want {
			t.Errorf("BuildCommandFilter(%q, %q) = %q, want %q",
				tc.prefix, tc.chargePointID, got, tc.want)
		}
	}

	// The filter has to cover both command topics, otherwise one of them would
	// never be delivered.
	for _, prefix := range []string{defaultPrefix, multiLevelPrefix} {
		filter := BuildCommandFilter(prefix, "cp-001")
		filterPrefix := strings.TrimSuffix(filter, "+")
		for _, suffix := range []string{TopicSetEnable, TopicSetMaxCurrent} {
			topic := BuildTopic(prefix, "cp-001", suffix)
			if !strings.HasPrefix(topic, filterPrefix) {
				t.Errorf("filter %q does not cover topic %q", filter, topic)
			}
			if rest := strings.TrimPrefix(topic, filterPrefix); strings.Contains(rest, "/") {
				t.Errorf("topic %q has more levels than the single level wildcard in %q covers", topic, filter)
			}
		}
		// The state topics must stay outside the command subscription.
		for _, suffix := range []string{TopicStatus, TopicEnabled, TopicPower, TopicEnergy, TopicAvailable, TopicMaxCurrent} {
			if strings.HasPrefix(BuildTopic(prefix, "cp-001", suffix), filterPrefix) {
				t.Errorf("filter %q also matches the state topic %q", filter, suffix)
			}
		}
	}
}

func TestParseCommandTopic(t *testing.T) {
	tests := []struct {
		name        string
		prefix      string
		topic       string
		wantID      string
		wantCommand string
	}{
		{name: "enable", prefix: defaultPrefix, topic: "easee2mqtt/cp-001/set/enable", wantID: "cp-001", wantCommand: TopicSetEnable},
		{name: "maxcurrent", prefix: defaultPrefix, topic: "easee2mqtt/cp-001/set/maxcurrent", wantID: "cp-001", wantCommand: TopicSetMaxCurrent},
		{name: "Easee serial as id", prefix: defaultPrefix, topic: "easee2mqtt/EH123456/set/enable", wantID: "EH123456", wantCommand: TopicSetEnable},
		{name: "renamed prefix", prefix: renamedPrefix, topic: "wallbox/cp-001/set/enable", wantID: "cp-001", wantCommand: TopicSetEnable},
		{
			// The whole prefix is cut off, so the charge point id is the level
			// after "home/chargers" and not "chargers".
			name:        "multi level prefix",
			prefix:      multiLevelPrefix,
			topic:       "home/chargers/cp-001/set/enable",
			wantID:      "cp-001",
			wantCommand: TopicSetEnable,
		},
		{
			name:        "multi level prefix with maxcurrent",
			prefix:      multiLevelPrefix,
			topic:       "home/chargers/EH123456/set/maxcurrent",
			wantID:      "EH123456",
			wantCommand: TopicSetMaxCurrent,
		},
		{
			name:        "three level prefix",
			prefix:      "home/garage/chargers",
			topic:       "home/garage/chargers/cp-001/set/enable",
			wantID:      "cp-001",
			wantCommand: TopicSetEnable,
		},
		{
			// A charge point id that repeats a prefix level must not confuse the
			// split.
			name:        "charge point id repeats a prefix level",
			prefix:      multiLevelPrefix,
			topic:       "home/chargers/chargers/set/enable",
			wantID:      "chargers",
			wantCommand: TopicSetEnable,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotID, gotCommand, err := ParseCommandTopic(tc.prefix, tc.topic)
			if err != nil {
				t.Fatalf("ParseCommandTopic(%q, %q) unexpected error: %v", tc.prefix, tc.topic, err)
			}
			if gotID != tc.wantID {
				t.Errorf("charge point id = %q, want %q", gotID, tc.wantID)
			}
			if gotCommand != tc.wantCommand {
				t.Errorf("command = %q, want %q", gotCommand, tc.wantCommand)
			}
		})
	}
}

// TestParseCommandTopicErrors covers everything a wildcard subscription or a
// misconfigured dashboard can deliver. Nothing here may be guessed at.
func TestParseCommandTopicErrors(t *testing.T) {
	tests := []struct {
		name   string
		prefix string
		topic  string
	}{
		{name: "empty topic", prefix: defaultPrefix, topic: ""},
		{name: "foreign namespace", prefix: defaultPrefix, topic: "homeassistant/cp-001/set/enable"},
		{name: "state topic, not a command", prefix: defaultPrefix, topic: "easee2mqtt/cp-001/status"},
		{name: "missing command level", prefix: defaultPrefix, topic: "easee2mqtt/cp-001/set"},
		{name: "empty command level", prefix: defaultPrefix, topic: "easee2mqtt/cp-001/set/"},
		{name: "empty charge point id", prefix: defaultPrefix, topic: "easee2mqtt//set/enable"},
		{name: "get instead of set", prefix: defaultPrefix, topic: "easee2mqtt/cp-001/get/enable"},
		{name: "unknown command", prefix: defaultPrefix, topic: "easee2mqtt/cp-001/set/reboot"},
		{name: "command with the wrong case", prefix: defaultPrefix, topic: "easee2mqtt/cp-001/set/Enable"},
		{name: "one level too deep", prefix: defaultPrefix, topic: "easee2mqtt/cp-001/set/enable/now"},
		{name: "leading slash shifts every level", prefix: defaultPrefix, topic: "/easee2mqtt/cp-001/set/enable"},
		{name: "trailing slash", prefix: defaultPrefix, topic: "easee2mqtt/cp-001/set/enable/"},
		{name: "prefix without the rest", prefix: defaultPrefix, topic: "easee2mqtt"},
		{name: "prefix with a trailing slash only", prefix: defaultPrefix, topic: "easee2mqtt/"},
		{name: "prefix is only a substring of the topic root", prefix: defaultPrefix, topic: "easee2mqtt-test/cp-001/set/enable"},
		{name: "maxcurrent misspelled", prefix: defaultPrefix, topic: "easee2mqtt/cp-001/set/max_current"},
		{name: "charge point id containing a slash", prefix: defaultPrefix, topic: "easee2mqtt/site-a/cp-001/set/enable"},

		// Multi level prefix: the topic must match the prefix completely.
		{name: "second prefix level differs", prefix: multiLevelPrefix, topic: "home/wallboxes/cp-001/set/enable"},
		{name: "only the first prefix level matches", prefix: multiLevelPrefix, topic: "home/cp-001/set/enable"},
		{name: "topic is exactly the multi level prefix", prefix: multiLevelPrefix, topic: "home/chargers"},
		{name: "prefix levels appear later in the topic", prefix: multiLevelPrefix, topic: "site/home/chargers/cp-001/set/enable"},
		{name: "topic uses the default prefix instead", prefix: multiLevelPrefix, topic: "easee2mqtt/cp-001/set/enable"},
		{name: "extra level between prefix and id", prefix: multiLevelPrefix, topic: "home/chargers/garage/cp-001/set/enable"},

		// An invalid prefix must be reported, not silently used.
		{name: "empty prefix", prefix: "", topic: "easee2mqtt/cp-001/set/enable"},
		{name: "prefix with a trailing slash", prefix: "easee2mqtt/", topic: "easee2mqtt/cp-001/set/enable"},
		{name: "prefix with a leading slash", prefix: "/easee2mqtt", topic: "/easee2mqtt/cp-001/set/enable"},
		{name: "wildcard prefix", prefix: "+", topic: "easee2mqtt/cp-001/set/enable"},
		{name: "multi level wildcard prefix", prefix: "easee2mqtt/#", topic: "easee2mqtt/cp-001/set/enable"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotID, gotCommand, err := ParseCommandTopic(tc.prefix, tc.topic)
			if err == nil {
				t.Fatalf("ParseCommandTopic(%q, %q) = (%q, %q, nil), want error",
					tc.prefix, tc.topic, gotID, gotCommand)
			}
			if gotID != "" || gotCommand != "" {
				t.Errorf("ParseCommandTopic(%q, %q) = (%q, %q) on error, want empty values",
					tc.prefix, tc.topic, gotID, gotCommand)
			}
		})
	}
}

// TestParseCommandTopicRoundTrip: everything BuildTopic produces for a command
// has to be understood by ParseCommandTopic, for every supported prefix.
func TestParseCommandTopicRoundTrip(t *testing.T) {
	prefixes := []string{defaultPrefix, renamedPrefix, multiLevelPrefix, "home/garage/chargers", "a"}
	ids := []string{"cp-001", "EH123456", "wallbox_garage", "a"}
	commands := []string{TopicSetEnable, TopicSetMaxCurrent}

	for _, prefix := range prefixes {
		for _, id := range ids {
			for _, command := range commands {
				topic := BuildTopic(prefix, id, command)
				gotID, gotCommand, err := ParseCommandTopic(prefix, topic)
				if err != nil {
					t.Errorf("ParseCommandTopic(%q, %q) returned an error for a self built topic: %v",
						prefix, topic, err)
					continue
				}
				if gotID != id || gotCommand != command {
					t.Errorf("round trip of (%q, %q, %q) gave (%q, %q)", prefix, id, command, gotID, gotCommand)
				}
			}
		}
	}
}

// TestStateTopicsAreNotCommandTopics: publishing a state must never be routed
// back in as a command.
func TestStateTopicsAreNotCommandTopics(t *testing.T) {
	for _, prefix := range []string{defaultPrefix, multiLevelPrefix} {
		for _, suffix := range []string{TopicStatus, TopicEnabled, TopicPower, TopicEnergy, TopicAvailable, TopicMaxCurrent} {
			topic := BuildTopic(prefix, "cp-001", suffix)
			if _, _, err := ParseCommandTopic(prefix, topic); err == nil {
				t.Errorf("state topic %q was accepted as a command topic", topic)
			}
		}
	}
}

// TestMaxCurrentStateTopicIsSeparateFromTheCommandTopic guards the pair that is
// easiest to confuse: <prefix>/<cp>/maxcurrent mirrors what the bridge has
// remembered and is read back after a restart, while <prefix>/<cp>/set/maxcurrent
// is the command a controller writes. If the mirror were parsed as a command, the
// bridge would command itself in a loop from its own retained value.
func TestMaxCurrentStateTopicIsSeparateFromTheCommandTopic(t *testing.T) {
	for _, prefix := range []string{defaultPrefix, renamedPrefix, multiLevelPrefix} {
		mirror := BuildTopic(prefix, "cp-001", TopicMaxCurrent)
		command := BuildTopic(prefix, "cp-001", TopicSetMaxCurrent)

		if mirror == command {
			t.Fatalf("mirror and command topic are identical: %q", mirror)
		}
		if TopicMaxCurrent == TopicSetMaxCurrent {
			t.Fatal("the suffix constants are identical")
		}

		// The mirror must never be routed into the command handler.
		if id, cmd, err := ParseCommandTopic(prefix, mirror); err == nil {
			t.Errorf("ParseCommandTopic(%q, %q) accepted the mirror as command (%q, %q)",
				prefix, mirror, id, cmd)
		}
		// The command topic stays a command.
		if _, cmd, err := ParseCommandTopic(prefix, command); err != nil || cmd != TopicSetMaxCurrent {
			t.Errorf("ParseCommandTopic(%q, %q) = (%q, %v), want the maxcurrent command",
				prefix, command, cmd, err)
		}

		// The command subscription must not deliver the mirror, otherwise every
		// republish of the remembered value would arrive as a new command.
		filterPrefix := strings.TrimSuffix(BuildCommandFilter(prefix, "cp-001"), "+")
		if strings.HasPrefix(mirror, filterPrefix) {
			t.Errorf("command filter %q+ also matches the mirror topic %q", filterPrefix, mirror)
		}
		// And the mirror subscription must not swallow the command topic.
		if strings.HasPrefix(command, mirror+"/") || command == mirror {
			t.Errorf("mirror subscription %q covers the command topic %q", mirror, command)
		}
	}
}

// TestTopicConstants pins the topic schema the README and the evcc
// configuration depend on. TopicPrefix is only the default of MQTT_TOPIC_PREFIX.
func TestTopicConstants(t *testing.T) {
	tests := []struct {
		got  string
		want string
	}{
		{TopicPrefix, "easee2mqtt"},
		{TopicStatus, "status"},
		{TopicEnabled, "enabled"},
		{TopicPower, "power"},
		{TopicEnergy, "energy"},
		{TopicAvailable, "available"},
		{TopicMaxCurrent, "maxcurrent"},
		{TopicSetEnable, "set/enable"},
		{TopicSetMaxCurrent, "set/maxcurrent"},
	}
	for _, tc := range tests {
		if tc.got != tc.want {
			t.Errorf("topic constant = %q, want %q", tc.got, tc.want)
		}
	}
	if err := ValidateTopicPrefix(TopicPrefix); err != nil {
		t.Errorf("the default prefix %q does not pass its own validation: %v", TopicPrefix, err)
	}
}
