package firmware

import (
	"strconv"
	"strings"
	"testing"
)

func TestStatSnapshot(t *testing.T) {
	s := newSession(t)
	s.d.logs = nil
	s.p.w = testMap.wiring(2500)
	s.send(t, "StAt\r\n")
	got := s.output(t)
	_, table, found := strings.Cut(got, "Control\r\n")
	rows := strings.Split(strings.TrimSpace(table), "\r\n")
	if !found || len(rows) != 26 {
		t.Fatalf("expected header and 26 GPIOs, got %q", got)
	}
	for pin := 2; pin <= 27; pin++ {
		row := strings.Fields(rows[pin-2])
		if len(row) < 5 || row[0] != strconv.Itoa(pin) || row[2] != "HIGH" {
			t.Fatalf("GPIO %d: %v", pin, row)
		}
	}
	for _, name := range []string{"Player 1 Up", "Player 2 Up", "Player 1 Button 1", "Player 2 Start"} {
		if !strings.Contains(got, "Released  "+name+"\r\n") {
			t.Errorf("missing released control %s", name)
		}
	}
	if strings.Contains(got, "Button 3") || !strings.Contains(got, "-         Unmapped") {
		t.Fatal(got)
	}
}

func TestStatPolarity(t *testing.T) {
	p := panel{w: testMap.wiring(2500)}
	up1, up2 := uint32(1)<<testMap[0], uint32(1)<<testMap[8]
	p.w.low &^= up2
	got := p.pinStatus(header &^ up1)
	if !strings.Contains(got, "LOW    Pressed   Player 1 Up") ||
		!strings.Contains(got, "HIGH   Pressed   Player 2 Up") {
		t.Fatal(got)
	}
	got = p.pinStatus(header &^ up2)
	if !strings.Contains(got, "LOW    Released  Player 2 Up") {
		t.Fatal(got)
	}
}

func TestStatDuringSetup(t *testing.T) {
	s := newSession(t)
	s.send(t, "setup\r")
	s.output(t)
	s.press(t, 14)
	s.send(t, "stat\r")
	got := s.output(t)
	if !strings.Contains(got, "14    8  HIGH   Released  Player 1 Up") ||
		!strings.Contains(got, "Player 1 - press and release Down") || s.p.setup.slot != 1 {
		t.Fatal(got)
	}
}
