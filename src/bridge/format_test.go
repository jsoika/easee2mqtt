package bridge

import (
	"math"
	"strconv"
	"testing"
)

func TestFormatBool(t *testing.T) {
	if got := FormatBool(true); got != "true" {
		t.Errorf("FormatBool(true) = %q, want \"true\"", got)
	}
	if got := FormatBool(false); got != "false" {
		t.Errorf("FormatBool(false) = %q, want \"false\"", got)
	}
}

// TestFormatNumber pins the payload of the numeric topics. evcc parses these
// strings, so an exponent or a fixed decimal tail would be a regression.
func TestFormatNumber(t *testing.T) {
	tests := []struct {
		name  string
		value float64
		want  string
	}{
		{name: "energy in kWh", value: 15.23, want: "15.23"},
		{name: "power in watts", value: 7500, want: "7500"},
		{name: "three phase power", value: 11040, want: "11040"},
		{name: "zero", value: 0, want: "0"},
		{name: "whole number stays free of decimals", value: 16, want: "16"},
		{name: "one decimal", value: 10.5, want: "10.5"},
		{name: "negative export power", value: -4200, want: "-4200"},
		{name: "negative energy", value: -2.5, want: "-2.5"},
		{name: "small value keeps its decimals", value: 0.001, want: "0.001"},
		{name: "large lifetime register", value: 4711.23, want: "4711.23"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := FormatNumber(tc.value)
			if got != tc.want {
				t.Errorf("FormatNumber(%v) = %q, want %q", tc.value, got, tc.want)
			}
		})
	}
}

// TestFormatNumberRoundTrips: whatever ends up on the topic has to parse back
// into the same float, otherwise evcc reads a different value than the bridge
// measured.
func TestFormatNumberRoundTrips(t *testing.T) {
	values := []float64{0, 1, 15.23, 7500, 11040, -4200, 0.001, 4711.23, 2.73}

	for _, value := range values {
		formatted := FormatNumber(value)
		parsed, err := strconv.ParseFloat(formatted, 64)
		if err != nil {
			t.Errorf("FormatNumber(%v) = %q, which does not parse back: %v", value, formatted, err)
			continue
		}
		if parsed != value {
			t.Errorf("FormatNumber(%v) = %q, parses back as %v", value, formatted, parsed)
		}
	}
}

// TestFormatNumberNoExponent: values are never written in exponent notation,
// which a simple MQTT consumer may not understand.
func TestFormatNumberNoExponent(t *testing.T) {
	values := []float64{0.0001, 123456789, 1e-7, 1e21}
	for _, value := range values {
		formatted := FormatNumber(value)
		if containsAnyRune(formatted, "eE") {
			t.Errorf("FormatNumber(%v) = %q uses exponent notation", value, formatted)
		}
	}
}

// TestFormatNumberFloatArtifacts documents a cosmetic effect rather than a bug:
// a session energy derived by subtracting two meter readings is a float64
// subtraction, so the shortest round trippable representation can carry a long
// decimal tail. The value is numerically correct and parses fine, it just does
// not read nicely in an MQTT client.
func TestFormatNumberFloatArtifacts(t *testing.T) {
	session := 15.23 - 12.5
	formatted := FormatNumber(session)

	parsed, err := strconv.ParseFloat(formatted, 64)
	if err != nil {
		t.Fatalf("session energy payload %q does not parse: %v", formatted, err)
	}
	if math.Abs(parsed-2.73) > 1e-9 {
		t.Errorf("session energy = %q (%v), want approximately 2.73", formatted, parsed)
	}
	if formatted != "2.73" {
		t.Logf("note: session energy payload is %q instead of \"2.73\" (float64 artifact, value is correct)", formatted)
	}
}

// TestFormatNumberNonFinite documents what would reach the broker if a non
// finite value ever got through. All production paths validate before
// formatting (see ValidateMaxCurrent), so this only pins current behaviour.
func TestFormatNumberNonFinite(t *testing.T) {
	tests := []struct {
		value float64
		want  string
	}{
		{value: math.NaN(), want: "NaN"},
		{value: math.Inf(1), want: "+Inf"},
		{value: math.Inf(-1), want: "-Inf"},
	}
	for _, tc := range tests {
		if got := FormatNumber(tc.value); got != tc.want {
			t.Errorf("FormatNumber(%v) = %q, want %q", tc.value, got, tc.want)
		}
	}
}

func containsAnyRune(s, chars string) bool {
	for _, r := range s {
		for _, c := range chars {
			if r == c {
				return true
			}
		}
	}
	return false
}
