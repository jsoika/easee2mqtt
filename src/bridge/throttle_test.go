package bridge

import (
	"testing"
	"time"
)

func TestNewRateWindowRejectsUnusableLimits(t *testing.T) {
	if _, err := NewRateWindow(0, time.Minute); err == nil {
		t.Error("NewRateWindow(0, 1m) error = nil, want an error")
	}
	if _, err := NewRateWindow(10, 0); err == nil {
		t.Error("NewRateWindow(10, 0) error = nil, want an error")
	}
}

// TestRateWindowSpendsAndRefills walks a full budget and the wait that follows.
func TestRateWindowSpendsAndRefills(t *testing.T) {
	start := time.Date(2026, 7, 29, 12, 0, 0, 0, time.UTC)
	window, err := NewRateWindow(3, time.Minute)
	if err != nil {
		t.Fatalf("NewRateWindow: %v", err)
	}

	// Spread out, so the slots also become free one after the other.
	for i := range 3 {
		at := start.Add(time.Duration(i) * 10 * time.Second)
		if wait, ok := window.Reserve(at); !ok {
			t.Fatalf("request %d refused with wait %s, want it allowed", i+1, wait)
		}
	}

	// The budget is spent; the wait is until the first of the three expires.
	wait, ok := window.Reserve(start.Add(20 * time.Second))
	if ok {
		t.Fatal("the fourth request was allowed, want it refused")
	}
	if wait != 40*time.Second {
		t.Errorf("wait = %s, want 40s until the request from t+0s leaves the window", wait)
	}

	// One slot frees up per expiring request, not the whole budget at once.
	if _, ok := window.Reserve(start.Add(time.Minute + time.Millisecond)); !ok {
		t.Error("no slot freed after the first request left the window")
	}
	if _, ok := window.Reserve(start.Add(time.Minute + 2*time.Millisecond)); ok {
		t.Error("a second slot was free, want only the one that expired")
	}
}

// TestRateWindowRefusalCostsNoBudget: a refused request must not consume a slot,
// otherwise a caller that keeps polling can never recover.
func TestRateWindowRefusalCostsNoBudget(t *testing.T) {
	start := time.Date(2026, 7, 29, 12, 0, 0, 0, time.UTC)
	window, err := NewRateWindow(1, time.Minute)
	if err != nil {
		t.Fatalf("NewRateWindow: %v", err)
	}

	window.Reserve(start)
	// A hundred polls, all inside the one minute window.
	for i := range 100 {
		at := start.Add(time.Duration(i) * 500 * time.Millisecond)
		if _, ok := window.Reserve(at); ok {
			t.Fatalf("poll %d was allowed inside a spent window", i)
		}
	}

	if _, ok := window.Reserve(start.Add(time.Minute + time.Millisecond)); !ok {
		t.Error("the window never recovered after repeated refusals")
	}
}

func TestRateWindowRemaining(t *testing.T) {
	start := time.Date(2026, 7, 29, 12, 0, 0, 0, time.UTC)
	window, err := NewRateWindow(2, time.Minute)
	if err != nil {
		t.Fatalf("NewRateWindow: %v", err)
	}

	if got := window.Remaining(start); got != 2 {
		t.Errorf("Remaining on a fresh window = %d, want 2", got)
	}
	window.Reserve(start)
	if got := window.Remaining(start); got != 1 {
		t.Errorf("Remaining after one request = %d, want 1", got)
	}
	if got := window.Remaining(start.Add(2 * time.Minute)); got != 2 {
		t.Errorf("Remaining after the window passed = %d, want 2", got)
	}
}

// TestSiteWindowIsTheStricterBudget pins the two ported limits against each
// other: the site endpoints must never be served from the general budget.
func TestSiteWindowIsTheStricterBudget(t *testing.T) {
	generalPerHour := float64(GeneralRequestLimit) * float64(time.Hour) / float64(GeneralRequestWindow)
	sitePerHour := float64(SiteRequestLimit) * float64(time.Hour) / float64(SiteRequestWindow)

	if sitePerHour >= generalPerHour {
		t.Errorf("site budget %.0f/h is not stricter than the general %.0f/h", sitePerHour, generalPerHour)
	}
}
