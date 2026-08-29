package bridge

import (
	"math"
	"testing"
)

func TestParseEnablePayload(t *testing.T) {
	tests := []struct {
		name    string
		payload string
		want    bool
		wantErr bool
	}{
		{name: "true", payload: "true", want: true},
		{name: "false", payload: "false", want: false},
		{name: "1", payload: "1", want: true},
		{name: "0", payload: "0", want: false},
		{name: "on", payload: "on", want: true},
		{name: "off", payload: "off", want: false},
		{name: "ON uppercase", payload: "ON", want: true},
		{name: "OFF uppercase", payload: "OFF", want: false},
		{name: "TRUE uppercase", payload: "TRUE", want: true},
		{name: "surrounding whitespace is tolerated", payload: "  true\n", want: true},
		{name: "whitespace around on", payload: " on ", want: true},
		{name: "t shorthand", payload: "t", want: true},
		{name: "f shorthand", payload: "f", want: false},

		{name: "empty payload errors", payload: "", wantErr: true},
		{name: "whitespace only errors", payload: "   ", wantErr: true},
		{name: "arbitrary word errors", payload: "maybe", wantErr: true},
		{name: "numeric non boolean errors", payload: "2", wantErr: true},
		{name: "JSON payload errors", payload: `{"enabled":true}`, wantErr: true},
		{name: "enable spelled out errors", payload: "enable", wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseEnablePayload(tc.payload)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("ParseEnablePayload(%q) error = nil, want error", tc.payload)
				}
				if got {
					t.Errorf("ParseEnablePayload(%q) = true on error, want false so nothing gets started", tc.payload)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseEnablePayload(%q) unexpected error: %v", tc.payload, err)
			}
			if got != tc.want {
				t.Errorf("ParseEnablePayload(%q) = %v, want %v", tc.payload, got, tc.want)
			}
		})
	}
}

func TestParseMaxCurrentPayload(t *testing.T) {
	tests := []struct {
		name    string
		payload string
		want    float64
		wantErr bool
	}{
		{name: "16 A", payload: "16", want: 16},
		{name: "6 A minimum of a typical EV", payload: "6", want: 6},
		{name: "20 A", payload: "20", want: 20},
		{name: "32 A Easee Home maximum", payload: "32", want: 32},
		{name: "decimal current", payload: "10.5", want: 10.5},
		{name: "float notation of a whole number", payload: "16.0", want: 16},
		{name: "surrounding whitespace is tolerated", payload: " 16 \n", want: 16},
		{name: "80 A upper sanity bound is still accepted", payload: "80", want: 80},

		{name: "zero is rejected, stopping is done via set/enable", payload: "0", wantErr: true},
		{name: "negative current is rejected", payload: "-16", wantErr: true},
		{name: "above the sanity bound is rejected", payload: "81", wantErr: true},
		{name: "watts sent to the ampere topic are rejected", payload: "11000", wantErr: true},
		{name: "non numeric payload is rejected", payload: "sixteen", wantErr: true},
		{name: "empty payload is rejected", payload: "", wantErr: true},
		{name: "unit suffix is rejected", payload: "16A", wantErr: true},
		{name: "comma decimal separator is rejected", payload: "10,5", wantErr: true},
		{name: "NaN is rejected", payload: "NaN", wantErr: true},
		{name: "infinity is rejected", payload: "Inf", wantErr: true},
		{name: "JSON payload is rejected", payload: `{"maxcurrent":16}`, wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseMaxCurrentPayload(tc.payload)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("ParseMaxCurrentPayload(%q) = %v, want error", tc.payload, got)
				}
				if got != 0 {
					t.Errorf("ParseMaxCurrentPayload(%q) = %v on error, want 0", tc.payload, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseMaxCurrentPayload(%q) unexpected error: %v", tc.payload, err)
			}
			if got != tc.want {
				t.Errorf("ParseMaxCurrentPayload(%q) = %v, want %v", tc.payload, got, tc.want)
			}
		})
	}
}

func TestValidateMaxCurrent(t *testing.T) {
	tests := []struct {
		name    string
		amps    float64
		wantErr bool
	}{
		{name: "6 A", amps: 6},
		{name: "16 A", amps: 16},
		{name: "32 A", amps: 32},
		{name: "80 A is the inclusive upper bound", amps: 80},
		{name: "fractional current", amps: 10.5},

		{name: "0 A is rejected", amps: 0, wantErr: true},
		{name: "negative current is rejected", amps: -16, wantErr: true},
		{name: "just above the bound is rejected", amps: 80.0001, wantErr: true},
		{name: "watts on an ampere topic are rejected", amps: 11040, wantErr: true},
		{name: "NaN is rejected", amps: math.NaN(), wantErr: true},
		{name: "positive infinity is rejected", amps: math.Inf(1), wantErr: true},
		{name: "negative infinity is rejected", amps: math.Inf(-1), wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateMaxCurrent(tc.amps)
			if tc.wantErr && err == nil {
				t.Errorf("ValidateMaxCurrent(%v) = nil, want error", tc.amps)
			}
			if !tc.wantErr && err != nil {
				t.Errorf("ValidateMaxCurrent(%v) unexpected error: %v", tc.amps, err)
			}
		})
	}
}
