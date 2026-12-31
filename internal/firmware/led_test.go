package firmware

import (
	"strings"
	"testing"
)

func TestFaultSignal(t *testing.T) {
	for code := 2; code <= 6; code++ {
		var signal faultSignal
		now := ^uint32(0) - 500_000 // wrap the timer during the first marker
		check := func(on bool, duration uint32) {
			t.Helper()
			if signal.light(code, now) != on || signal.hold != duration {
				t.Fatalf("code %d at %d: want lit=%t for %d us, got %+v", code, now, on, duration, signal)
			}
			now += duration
			if signal.light(code, now-1) != on {
				t.Fatalf("code %d changed early at %d", code, now-1)
			}
		}
		for range 2 {
			check(true, 1_000_000)
			check(false, 500_000)
			for i := range code {
				if i > 0 {
					check(false, 180_000)
				}
				check(true, 120_000)
			}
			check(false, 1_380_000)
		}
	}
}

func TestMappingWarningAllowsSetup(t *testing.T) {
	s := newSession(t)
	s.p.w = wiring{}
	s.tick(0, 1)
	s.tick(0, 1_000_000)
	if s.p.warning.step != 2 {
		t.Fatal("expected the pause after the long marker")
	}
	start := clock
	s.send(t, "setup\r")
	if msg := s.output(t); !strings.Contains(msg, "Setup started") || clock-start >= 500_000 {
		t.Fatalf("console stalled during the warning: %q", msg)
	}
	s.send(t, "cancel\r")
	s.output(t)
	if s.p.warning.step != 1 {
		t.Fatal("missing fresh marker after cancelling setup")
	}
}
