package bridge

import (
	"math"
	"testing"
	"time"
)

func TestClampCurrent(t *testing.T) {
	tests := []struct {
		name        string
		desired     float64
		minA        float64
		maxA        float64
		chargerMaxA float64
		want        float64
		wantClamped bool
	}{
		{name: "inside the range", desired: 10, minA: 6, maxA: 16, want: 10},
		{name: "below the minimum", desired: 3, minA: 6, maxA: 16, want: 6, wantClamped: true},
		{name: "above the configured maximum", desired: 32, minA: 6, maxA: 16, want: 16, wantClamped: true},
		{name: "the hardware ceiling is stricter", desired: 16, minA: 6, maxA: 32, chargerMaxA: 20, want: 16},
		{name: "above the hardware ceiling", desired: 32, minA: 6, maxA: 32, chargerMaxA: 20, want: 20, wantClamped: true},
		{name: "an unreported hardware ceiling does not clamp", desired: 32, minA: 6, maxA: 32, chargerMaxA: 0, want: 32},
		{name: "the configured maximum is stricter", desired: 32, minA: 6, maxA: 16, chargerMaxA: 32, want: 16, wantClamped: true},
		{name: "exactly the minimum", desired: 6, minA: 6, maxA: 16, want: 6},
		{name: "exactly the maximum", desired: 16, minA: 6, maxA: 16, want: 16},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, clamped, err := ClampCurrent(tc.desired, tc.minA, tc.maxA, tc.chargerMaxA)
			if err != nil {
				t.Fatalf("ClampCurrent unexpected error: %v", err)
			}
			if got != tc.want {
				t.Errorf("ClampCurrent(%g, %g, %g, %g) = %g, want %g",
					tc.desired, tc.minA, tc.maxA, tc.chargerMaxA, got, tc.want)
			}
			if clamped != tc.wantClamped {
				t.Errorf("clamped = %t, want %t", clamped, tc.wantClamped)
			}
		})
	}
}

func TestClampCurrentRejectsUnusableRanges(t *testing.T) {
	if _, _, err := ClampCurrent(math.NaN(), 6, 16, 0); err == nil {
		t.Error("ClampCurrent(NaN) error = nil, want one")
	}
	if _, _, err := ClampCurrent(math.Inf(1), 6, 16, 0); err == nil {
		t.Error("ClampCurrent(+Inf) error = nil, want one")
	}
	if _, _, err := ClampCurrent(10, 0, 16, 0); err == nil {
		t.Error("ClampCurrent with minimum 0 error = nil, want one")
	}
	if _, _, err := ClampCurrent(10, 16, 6, 0); err == nil {
		t.Error("ClampCurrent with maximum below minimum error = nil, want one")
	}
}

// TestClampCurrentHardwareCeilingBelowMinimum: writing above what the charger
// accepts only produces a rejected command, so its ceiling wins even when it
// undercuts the configured minimum.
func TestClampCurrentHardwareCeilingBelowMinimum(t *testing.T) {
	got, clamped, err := ClampCurrent(16, 6, 32, 4)
	if err != nil {
		t.Fatalf("ClampCurrent: %v", err)
	}
	if got != 4 {
		t.Errorf("ClampCurrent = %g, want the hardware ceiling 4", got)
	}
	if !clamped {
		t.Error("clamped = false, want true")
	}
}

func TestPlanCurrentWriteFirstSetpointGoesOutImmediately(t *testing.T) {
	now := time.Date(2026, 7, 29, 12, 0, 0, 0, time.UTC)

	plan, err := PlanCurrentWrite(CurrentWriteRequest{
		DesiredA:    16,
		MinA:        6,
		MaxA:        16,
		Now:         now,
		MinInterval: 5 * time.Second,
		StepA:       0.5,
	})
	if err != nil {
		t.Fatalf("PlanCurrentWrite: %v", err)
	}
	if plan.Action != CurrentWriteNow {
		t.Errorf("Action = %q, want %q", plan.Action, CurrentWriteNow)
	}
	if plan.AmpsA != 16 {
		t.Errorf("AmpsA = %g, want 16", plan.AmpsA)
	}
}

func TestPlanCurrentWriteSkipsSmallChanges(t *testing.T) {
	now := time.Date(2026, 7, 29, 12, 0, 0, 0, time.UTC)
	base := CurrentWriteRequest{
		MinA:            6,
		MaxA:            16,
		LastWrittenA:    16,
		HaveLastWritten: true,
		LastWriteAt:     now.Add(-time.Minute),
		Now:             now,
		MinInterval:     5 * time.Second,
		StepA:           0.5,
	}

	t.Run("below the threshold", func(t *testing.T) {
		request := base
		request.DesiredA = 15.8
		plan, err := PlanCurrentWrite(request)
		if err != nil {
			t.Fatalf("PlanCurrentWrite: %v", err)
		}
		if plan.Action != CurrentWriteSkip {
			t.Errorf("Action = %q, want %q", plan.Action, CurrentWriteSkip)
		}
	})

	t.Run("exactly the threshold is written", func(t *testing.T) {
		request := base
		request.DesiredA = 15.5
		plan, err := PlanCurrentWrite(request)
		if err != nil {
			t.Fatalf("PlanCurrentWrite: %v", err)
		}
		if plan.Action != CurrentWriteNow {
			t.Errorf("Action = %q, want %q", plan.Action, CurrentWriteNow)
		}
	})

	t.Run("Force writes the same value again for the TTL", func(t *testing.T) {
		request := base
		request.DesiredA = 16
		request.Force = true
		plan, err := PlanCurrentWrite(request)
		if err != nil {
			t.Fatalf("PlanCurrentWrite: %v", err)
		}
		if plan.Action != CurrentWriteNow {
			t.Errorf("Action = %q, want %q", plan.Action, CurrentWriteNow)
		}
	})
}

func TestPlanCurrentWriteDefersWithinTheInterval(t *testing.T) {
	now := time.Date(2026, 7, 29, 12, 0, 0, 0, time.UTC)

	plan, err := PlanCurrentWrite(CurrentWriteRequest{
		DesiredA:        6,
		MinA:            6,
		MaxA:            16,
		LastWrittenA:    16,
		HaveLastWritten: true,
		LastWriteAt:     now.Add(-2 * time.Second),
		Now:             now,
		MinInterval:     5 * time.Second,
		StepA:           0.5,
	})
	if err != nil {
		t.Fatalf("PlanCurrentWrite: %v", err)
	}
	if plan.Action != CurrentWriteDefer {
		t.Fatalf("Action = %q, want %q", plan.Action, CurrentWriteDefer)
	}
	if plan.Wait != 3*time.Second {
		t.Errorf("Wait = %s, want 3s", plan.Wait)
	}
}

// TestPlanCurrentWriteCoalescesAStormOfSetpoints is the acceptance test from
// C-02: a hundred setpoint changes within ten seconds must cost at most three
// requests and must end on the last value the controller asked for.
//
// It replays what the backend does — re-plan with the *current* setpoint when
// the wait expires, never with the queued one — so the intermediate values are
// dropped rather than written late.
func TestPlanCurrentWriteCoalescesAStormOfSetpoints(t *testing.T) {
	const (
		changes     = 100
		span        = 10 * time.Second
		minInterval = 5 * time.Second
	)
	start := time.Date(2026, 7, 29, 12, 0, 0, 0, time.UTC)

	var (
		written         []float64
		lastWrittenA    float64
		haveLastWritten bool
		lastWriteAt     time.Time
		desired         float64
	)

	// A controller regulating on solar surplus: a new setpoint every 100 ms,
	// sweeping the whole range.
	for i := range changes {
		now := start.Add(time.Duration(i) * span / changes)
		desired = 6 + float64(i%11)

		plan, err := PlanCurrentWrite(CurrentWriteRequest{
			DesiredA:        desired,
			MinA:            6,
			MaxA:            16,
			LastWrittenA:    lastWrittenA,
			HaveLastWritten: haveLastWritten,
			LastWriteAt:     lastWriteAt,
			Now:             now,
			MinInterval:     minInterval,
			StepA:           0.5,
		})
		if err != nil {
			t.Fatalf("PlanCurrentWrite at change %d: %v", i, err)
		}
		if plan.Action != CurrentWriteNow {
			continue
		}
		written = append(written, plan.AmpsA)
		lastWrittenA = plan.AmpsA
		haveLastWritten = true
		lastWriteAt = now
	}

	// The final setpoint must reach the charger, so the caller re-plans once the
	// interval is over — which is exactly what the backend's timer does.
	settleAt := lastWriteAt.Add(minInterval)
	plan, err := PlanCurrentWrite(CurrentWriteRequest{
		DesiredA:        desired,
		MinA:            6,
		MaxA:            16,
		LastWrittenA:    lastWrittenA,
		HaveLastWritten: haveLastWritten,
		LastWriteAt:     lastWriteAt,
		Now:             settleAt,
		MinInterval:     minInterval,
		StepA:           0.5,
	})
	if err != nil {
		t.Fatalf("PlanCurrentWrite on settle: %v", err)
	}
	if plan.Action == CurrentWriteNow {
		written = append(written, plan.AmpsA)
	}

	if len(written) > 3 {
		t.Errorf("%d writes for %d setpoint changes in %s, want at most 3: %v",
			len(written), changes, span, written)
	}
	if len(written) == 0 {
		t.Fatal("no setpoint reached the charger at all")
	}
	if final := written[len(written)-1]; final != desired {
		t.Errorf("the charger ends on %g A, want the last requested %g A", final, desired)
	}
}

// TestPlanCurrentWriteClampsBeforeComparing: the threshold has to be judged on
// the value that would actually be written. Comparing the raw request would keep
// writing 32 A against a 16 A installation forever.
func TestPlanCurrentWriteClampsBeforeComparing(t *testing.T) {
	now := time.Date(2026, 7, 29, 12, 0, 0, 0, time.UTC)

	plan, err := PlanCurrentWrite(CurrentWriteRequest{
		DesiredA:        32,
		MinA:            6,
		MaxA:            16,
		LastWrittenA:    16,
		HaveLastWritten: true,
		LastWriteAt:     now.Add(-time.Minute),
		Now:             now,
		MinInterval:     5 * time.Second,
		StepA:           0.5,
	})
	if err != nil {
		t.Fatalf("PlanCurrentWrite: %v", err)
	}
	if plan.Action != CurrentWriteSkip {
		t.Errorf("Action = %q, want %q — 32 A clamps to the 16 A already written", plan.Action, CurrentWriteSkip)
	}
	if plan.AmpsA != 16 {
		t.Errorf("AmpsA = %g, want the clamped 16", plan.AmpsA)
	}
	if !plan.Clamped {
		t.Error("Clamped = false, want it reported so the log can say so")
	}
}

func TestPlanCurrentWriteRejectsUnusableRequests(t *testing.T) {
	if _, err := PlanCurrentWrite(CurrentWriteRequest{DesiredA: math.NaN(), MinA: 6, MaxA: 16}); err == nil {
		t.Error("PlanCurrentWrite(NaN) error = nil, want one")
	}
}
