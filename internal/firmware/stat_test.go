package firmware

import (
	"strconv"
	"strings"
	"testing"
)

// Expected BCM order along the physical header, excluding reserved pins.
var statGPIOs = [...]int{
	2, 3, 4, 14, 15, 17, 18, 27, 22, 23, 24, 10, 9,
	25, 11, 8, 7, 5, 6, 12, 13, 19, 16, 26, 20, 21,
}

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
	lastJ8 := 0
	for i, pin := range statGPIOs {
		row := strings.Fields(rows[i])
		if len(row) < 6 || row[0] != strconv.Itoa(pin) || row[2] != "-" || row[3] != "HIGH" {
			t.Fatalf("GPIO %d: %v", pin, row)
		}
		j8, err := strconv.Atoi(row[1])
		if err != nil || j8 <= lastJ8 {
			t.Fatalf("expected increasing J8 pins after %d, got %v", lastJ8, row)
		}
		lastJ8 = j8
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
	if !strings.Contains(got, "14    8  -        HIGH   Released  Player 1 Up") ||
		!strings.Contains(got, "Player 1 - press and release Down") || s.p.setup.slot != 1 {
		t.Fatal(got)
	}
}

func TestStatChanges(t *testing.T) {
	var p panel // Unmapped pins also report electrical changes.
	const both = 1<<2 | 1<<27
	for _, tc := range []struct {
		high, changed uint32
	}{
		{0, 0},
		{both, both},
		{both, 0},
		{1 << 2, 1 << 27},
		{1 << 27, both},
	} {
		got := p.pinStatus(tc.high)
		_, table, found := strings.Cut(got, "Changed  Level  State     Control\r\n")
		rows := strings.Split(strings.TrimSuffix(table, "\r\n"), "\r\n")
		if !found || len(rows) != 26 {
			t.Fatalf("unexpected stat table: %q", got)
		}
		for i, line := range rows {
			want := "-"
			if tc.changed&(1<<statGPIOs[i]) != 0 {
				want = "YES"
			}
			if fields := strings.Fields(line); len(fields) < 3 || fields[2] != want {
				t.Fatalf("levels %#x: expected Changed %s in %q", tc.high, want, line)
			}
		}
	}
}

func TestMonitor(t *testing.T) {
	s := newSession(t)
	s.d.logs = nil
	s.p.w = testMap.wiring(2500)
	s.send(t, "MoNiToR\r\n")
	if got := s.output(t); !strings.HasPrefix(got, "MoNiToR\r\nMonitoring") || !s.d.serial.watch.active {
		t.Fatalf("monitor start: %q", got)
	}
	s.tick(0, 1)
	if s.d.serial.replying() {
		t.Fatal("idle monitor produced output")
	}
	pin := testMap[0]
	s.tick(1<<pin, 1)
	s.tick(1<<pin, 5000)
	if s.d.current != (report{}) || s.d.busy {
		t.Fatal("monitor sent a key")
	}
	s.tick(0, 1)
	label := "GPIO " + strconv.Itoa(int(pin))
	if got := s.output(t); got != label+" LOW\r\n"+label+" HIGH\r\n" {
		t.Fatalf("unexpected edges: %q", got)
	}
	s.send(t, "st")
	if got := s.output(t); got != "st" || !s.d.serial.watch.active {
		t.Fatalf("partial command echo: %q", got)
	}
	s.send(t, "at\r")
	if got := s.output(t); !strings.HasPrefix(got, "at\r\nBCM") || s.d.serial.watch.active {
		t.Fatalf("stat did not replace monitor: %q", got)
	}
}

func TestMonitorExitHeld(t *testing.T) {
	s := newSession(t)
	s.d.logs = nil
	s.p.w = testMap.wiring(2500)
	s.send(t, "stat+\r")
	s.output(t)
	held := uint32(1) << testMap[0]
	s.tick(held, 1)
	s.d.serial.feed(3)
	s.tick(held, 5000)
	if s.d.serial.watch.active || !s.p.waitRelease || s.d.current != (report{}) {
		t.Fatal("held key leaked on exit")
	}
	s.tick(0, 1)
	if s.p.waitRelease {
		t.Fatal("neutral did not rearm controls")
	}
}

func TestMonitorQueue(t *testing.T) {
	var m pinMonitor
	var buf [256]byte
	m.sample(1<<1|1<<2|1<<27|1<<28, 0, 0)
	for _, want := range []string{"GPIO 2 HIGH\r\n", "GPIO 27 HIGH\r\n", ""} {
		n := m.next(&buf)
		if string(buf[:n]) != want {
			t.Fatalf("got %q, want %q", buf[:n], want)
		}
	}
	for i := 0; i <= len(m.queue); i++ {
		m.sample(m.previous^4, 0, 0)
	}
	if !m.overflow || m.count != len(m.queue) {
		t.Fatal("missing overflow indication")
	}
}

func TestMonitorStopKeys(t *testing.T) {
	for _, key := range []byte{3, 27} {
		var term terminal
		term.watch.active = true
		term.feed('s')
		term.feed(key)
		if term.watch.active || term.n != 0 || term.bad || term.cmd != 0 {
			t.Fatalf("stop key %d left pending input", key)
		}
		for _, c := range []byte("stat\r") {
			term.feed(c)
		}
		if term.cmd != cmdStat {
			t.Fatalf("lost next command after key %d", key)
		}
	}
}

func TestMonitorDebounce(t *testing.T) {
	const a, b = 1 << 2, 1 << 27
	var m pinMonitor
	var buf [256]byte
	start := ^uint32(0) - 800
	check := func(us, high uint32, want string) {
		t.Helper()
		m.sample(high, start+us, 2500)
		n := m.next(&buf)
		if string(buf[:n]) != want || m.count != 0 {
			t.Fatalf("at %d us got %q with %d queued, want %q", us, buf[:n], m.count, want)
		}
	}
	check(0, a, "GPIO 2 HIGH\r\n")
	check(100, 0, "")
	check(200, a|b, "GPIO 27 HIGH\r\n")
	check(900, b, "")
	check(2500, b, "")
	check(2700, 0, "GPIO 27 LOW\r\n")
	check(3399, 0, "")
	check(3400, 0, "GPIO 2 LOW\r\n")
	check(6000, a, "GPIO 2 HIGH\r\n")
	check(6100, 0, "")
	check(6200, a, "")
	check(8700, a, "")
}
