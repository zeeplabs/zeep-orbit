package auth

import (
	"testing"
	"time"
)

func TestLogLimiter(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	l := newLogLimiter(3, time.Minute)
	l.now = func() time.Time { return now }

	for i := 0; i < 3; i++ {
		if ok, dropped := l.allow(); !ok || dropped != 0 {
			t.Fatalf("call %d: allow() = %v, %d; want true, 0", i, ok, dropped)
		}
	}
	for i := 0; i < 5; i++ {
		if ok, _ := l.allow(); ok {
			t.Fatalf("call over the cap should be suppressed")
		}
	}

	now = now.Add(61 * time.Second)
	ok, dropped := l.allow()
	if !ok || dropped != 5 {
		t.Fatalf("new window: allow() = %v, %d; want true, 5 suppressed reported once", ok, dropped)
	}
	if ok, dropped := l.allow(); !ok || dropped != 0 {
		t.Fatalf("suppressed count must be reported once, got %v, %d", ok, dropped)
	}
}

func TestRedirectAllowed_LogIsCapped(t *testing.T) {
	h, _, reg := newRedirectTestHandler(t, "redirect_test_app", nil)
	app, _ := reg.Get("redirect_test_app")
	h.rejectLog = newLogLimiter(2, time.Hour)
	// Every call is rejected (empty allowlist); the decision must stay false
	// regardless of whether the line was logged.
	for i := 0; i < 10; i++ {
		if h.redirectAllowed(app, "https://orbit-redirect-test.invalid/") {
			t.Fatalf("call %d allowed a redirect on an empty allowlist", i)
		}
	}
	if h.rejectLog.count != 2 || h.rejectLog.suppressed != 8 {
		t.Fatalf("limiter state count=%d suppressed=%d, want 2 and 8", h.rejectLog.count, h.rejectLog.suppressed)
	}
}
