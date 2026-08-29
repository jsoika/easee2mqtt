package bridge

import (
	"reflect"
	"strings"
	"testing"
)

func TestSelectChargers(t *testing.T) {
	tests := []struct {
		name       string
		configured []string
		available  []string
		want       []string
		wantErr    string
	}{
		{
			name:      "no configuration serves the whole account",
			available: []string{"EH123456", "EH654321"},
			want:      []string{"EH123456", "EH654321"},
		},
		{
			name:       "a configured subset is honoured",
			configured: []string{"EH654321"},
			available:  []string{"EH123456", "EH654321"},
			want:       []string{"EH654321"},
		},
		{
			name:       "the configured order wins over the account order",
			configured: []string{"EH654321", "EH123456"},
			available:  []string{"EH123456", "EH654321"},
			want:       []string{"EH654321", "EH123456"},
		},
		{
			name:       "a typo names the ids that do exist",
			configured: []string{"EH12345"},
			available:  []string{"EH123456", "EH654321"},
			wantErr:    "EH123456, EH654321",
		},
		{
			name:       "an empty account is an error, not an empty selection",
			configured: nil,
			available:  nil,
			wantErr:    "owns no chargers",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := SelectChargers(tc.configured, tc.available)

			if tc.wantErr != "" {
				if err == nil {
					t.Fatalf("SelectChargers(%v, %v) error = nil, want one mentioning %q",
						tc.configured, tc.available, tc.wantErr)
				}
				if !strings.Contains(err.Error(), tc.wantErr) {
					t.Errorf("error = %q, want it to mention %q", err, tc.wantErr)
				}
				return
			}

			if err != nil {
				t.Fatalf("SelectChargers(%v, %v) unexpected error: %v", tc.configured, tc.available, err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("SelectChargers(%v, %v) = %v, want %v", tc.configured, tc.available, got, tc.want)
			}
		})
	}
}

// TestSelectChargersDoesNotAliasTheInput: the caller keeps the discovered list
// and the selection is handed to the wiring; sharing the backing array would let
// one change the other.
func TestSelectChargersDoesNotAliasTheInput(t *testing.T) {
	available := []string{"EH123456", "EH654321"}

	selected, err := SelectChargers(nil, available)
	if err != nil {
		t.Fatalf("SelectChargers: %v", err)
	}
	selected[0] = "changed"

	if available[0] != "EH123456" {
		t.Errorf("available[0] = %q, want it untouched", available[0])
	}
}

// TestSelectChargersReportsEveryTypoAtOnce: fixing one id per restart is a poor
// way to find out that two are wrong.
func TestSelectChargersReportsEveryTypoAtOnce(t *testing.T) {
	_, err := SelectChargers([]string{"EH000001", "EH000002"}, []string{"EH123456"})
	if err == nil {
		t.Fatal("SelectChargers error = nil, want one")
	}
	for _, id := range []string{"EH000001", "EH000002"} {
		if !strings.Contains(err.Error(), id) {
			t.Errorf("error = %q, want it to name %q", err, id)
		}
	}
}
