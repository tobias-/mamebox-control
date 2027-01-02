package firmware

import (
	"bytes"
	"strings"
	"testing"
)

type session struct {
	p    panel
	d    *controller
	card *testCard
}

func newSession(t *testing.T) *session {
	t.Helper()
	d := serialFixture(t, 0)
	registers[levels] = header
	card := newCard()
	s := &session{bootPanel("mamebox=probe debounce_us=3300", card), d, card}
	d.setDTR(t, 1)
	d.event(in2, complete)
	return s
}

func (s *session) tick(raw, delta uint32) {
	clock += delta
	registers[levels] = header &^ raw
	s.p.scan(s.d, clock)
	s.d.poll(clock)
}

func (s *session) send(t *testing.T, line string) {
	t.Helper()
	if read32(out3)&enable == 0 || len(line) > int(s.d.bulkSize()) {
		t.Fatal("command receiver not ready")
	}
	for i := 0; i < len(line); i += 4 {
		var word [4]byte
		copy(word[:], line[i:])
		registers[commandAddr+uint32(i)] = le.Uint32(word[:])
	}
	registers[out3+epSize] = s.d.bulkSize() - uint32(len(line))
	s.d.event(out3, complete)
	for i := 0; i < len(line)/4+2; i++ {
		s.tick(0, 1)
	}
}

func (s *session) output(t *testing.T) string {
	t.Helper()
	var text bytes.Buffer
	for i := 0; s.d.serial.replying(); i++ {
		if i >= 40 { // stat spans multiple CDC buffers.
			t.Fatal("console stalled")
		}
		if n := s.d.serial.flight; n != 0 {
			text.Write(dmaBytes(logAddr, n))
			s.d.event(in3, complete)
		}
		s.tick(0, 1)
	}
	s.tick(0, 16000)
	return text.String()
}

func (s *session) press(t *testing.T, pin uint8) string {
	t.Helper()
	for _, raw := range []uint32{1 << pin, 0} {
		s.tick(raw, 1)
		s.tick(raw, 16000)
		if s.d.current != (report{}) || s.d.busy {
			t.Fatal("wizard leaked HID input")
		}
	}
	return s.output(t)
}

func TestSerialWizard(t *testing.T) {
	for _, three := range []bool{false, true} {
		s := newSession(t)
		s.d.logs = nil // console must work with logging off
		want := testMap
		s.send(t, "Se")
		if s.p.setup.mask != 0 {
			t.Fatal("acted on incomplete command")
		}
		if three {
			s.send(t, "TUP 3\r\n")
			want[6], want[14] = 6, 5
		} else {
			s.send(t, "TUx\bP\r\n")
		}
		msg := s.output(t)
		for i, pin := range want {
			if pin == 0 {
				continue
			}
			player := "Player 1"
			if i >= 8 {
				player = "Player 2"
			}
			if !strings.Contains(msg, player) || !strings.Contains(msg, controls[i%8]) {
				t.Fatalf("slot %d: unexpected prompt %q", i, msg)
			}
			msg = s.press(t, pin)
		}
		if !strings.Contains(msg, "Type save") || !strings.Contains(msg, "P2:") || len(s.card.writes) != 0 {
			t.Fatal(msg)
		}
		s.send(t, "undo\n")
		if msg = s.output(t); !strings.Contains(msg, "Start") {
			t.Fatal(msg)
		}
		s.press(t, want[15])
		s.card.failWrite = true
		s.send(t, "save\n")
		if msg = s.output(t); !strings.Contains(msg, "failed") || !s.p.w.probe {
			t.Fatal(msg)
		}
		s.card.failWrite = false
		s.send(t, "save\n")
		if msg = s.output(t); !strings.Contains(msg, "Saved and verified") || s.p.setup.mask != 0 {
			t.Fatal(msg)
		}
		if s.p.w != want.wiring(3300) {
			t.Fatalf("incorrect live mapping %+v", s.p.w)
		}
		reboot := bootPanel("mamebox=probe debounce_us=3300", s.card)
		if reboot.w != s.p.w {
			t.Fatal("reboot lost the map")
		}
		s.tick(1<<14|1<<26, 20000)
		var chord report
		chord.press(keys[0])
		chord.press(keys[15])
		if s.d.current != chord {
			t.Fatalf("no live HID chord: %x", s.d.current)
		}
	}
}

func TestWizardRejectsInvalidInput(t *testing.T) {
	s := newSession(t)
	s.send(t, "setup\r")
	s.output(t)
	s.send(t, "save\n")
	if msg := s.output(t); !strings.Contains(msg, "Finish every") {
		t.Fatal(msg)
	}
	s.tick(1<<14, 10)
	s.tick(0, 14000)
	s.tick(0, 16000)
	if s.p.setup.slot != 0 {
		t.Fatal("bounce advanced wizard")
	}
	s.tick(1<<14, 1)
	s.tick(1<<14, 16000)
	s.tick(1<<14|1<<15, 1)
	if msg := s.output(t); !strings.Contains(msg, "More than one") || s.p.setup.slot != 0 {
		t.Fatal(msg)
	}
	s.press(t, 14)
	s.tick(1<<14, 1)
	s.tick(1<<14, 16000)
	if msg := s.output(t); !strings.Contains(msg, "already assigned") || s.p.setup.slot != 1 {
		t.Fatal(msg)
	}
	s.send(t, "cancel\r")
	if msg := s.output(t); !strings.Contains(msg, "cancelled") || len(s.card.writes) != 0 || !s.p.w.probe {
		t.Fatal(msg)
	}
}

func TestWizardDisconnect(t *testing.T) {
	for _, how := range []string{"dtr", "reset", "timeout", "ctrl-c"} {
		t.Run(how, func(t *testing.T) {
			s := newSession(t)
			s.send(t, strings.Repeat("x", 17)+"setup\n")
			if s.p.setup.mask != 0 {
				t.Fatal("overlong command accepted")
			}
			s.send(t, "setup\n")
			if !s.d.serial.sendingReply {
				t.Fatal("expected a pending prompt")
			}
			switch how {
			case "dtr":
				s.d.setDTR(t, 0)
			case "reset":
				registers[interrupts] = busReset
				s.d.poll(clock)
			case "timeout":
				clock += 120000001
			case "ctrl-c":
				s.send(t, "\x03")
			}
			s.tick(0, 1)
			if s.p.setup.mask != 0 || len(s.card.writes) != 0 || !s.p.w.probe {
				t.Fatal("session not cancelled")
			}
		})
	}
}

func TestSetupMissingFile(t *testing.T) {
	s := newSession(t)
	s.p = bootPanel("mamebox=probe", nil)
	s.send(t, "setup\r")
	if msg := s.output(t); !strings.Contains(msg, "SD unavailable") || s.p.setup.mask != 0 {
		t.Fatal(msg)
	}
}

func TestConsoleDoesNotStarveGameplay(t *testing.T) {
	s := newSession(t)
	s.p.w = testMap.wiring(2500)
	if n := testing.AllocsPerRun(1000, func() {
		for _, c := range []byte("help\n") {
			s.d.serial.feed(c)
		}
		// Hold the host reader stopped and change every switch.
		s.tick(daughterboard, 3000)
		s.d.event(in1, complete)
		s.tick(0, 3000)
		s.d.event(in1, complete)
	}); n != 0 {
		t.Fatalf("allocations per cycle: %f", n)
	}
	if s.d.current != (report{}) || s.d.busy || s.p.play.pressed != 0 {
		t.Fatal("stuck key")
	}
}

func TestPromptWaitsForLogBoundary(t *testing.T) {
	s := newSession(t)
	s.d.logs.Info().Msg(strings.Repeat("x", 115))
	s.tick(0, 1)
	s.tick(0, 1)
	s.send(t, "setup\r")
	if !s.d.serial.interactive || s.d.serial.sendingReply {
		t.Fatal("setup interrupted a log packet")
	}
	text := s.output(t)
	if !strings.HasPrefix(text, "{") || !strings.Contains(text, "}\r\nsetup\r\nSetup started.") {
		t.Fatalf("interleaved output %q", text)
	}
	if s.d.logs.count != 0 {
		t.Fatal("log not acknowledged")
	}
}

func TestCommandEcho(t *testing.T) {
	s := newSession(t)
	s.d.logs = nil
	for _, key := range []string{"S", "e", "t", "x", "\x7f", "u", "p"} {
		s.send(t, key)
		want := key
		if key == "\x7f" {
			want = "\b \b"
		}
		if got := s.output(t); got != want {
			t.Fatalf("echo %q, want %q", got, want)
		}
	}
	s.send(t, "\r\n")
	if got := s.output(t); !strings.HasPrefix(got, "\r\nSetup started.") {
		t.Fatalf("unexpected prompt %q", got)
	}
	s.send(t, "sa")
	s.send(t, "ve\n")
	if got := s.output(t); !strings.HasPrefix(got, "save\r\nFinish every") {
		t.Fatalf("lost command during echo %q", got)
	}
}

func TestNoModemEcho(t *testing.T) {
	s := newSession(t)
	s.d.logs = nil
	for _, c := range []byte("AT\rrz\r**\x18") {
		s.send(t, string(c))
		if s.d.serial.replying() || s.d.serial.flight != 0 {
			t.Fatalf("echoed modem traffic at %q", c)
		}
	}
}

func TestDualStartSleep(t *testing.T) {
	s := newSession(t)
	s.d.logs = nil
	s.p.w = testMap.wiring(2500)
	a, b := uint32(1)<<testMap[7], uint32(1)<<testMap[15]
	both := a | b
	s.tick(a, 1)
	s.tick(both, 6_000_000)
	s.tick(both, 4_999_999)
	if s.d.sleep.queued || s.d.current[4] != 0xc0 {
		t.Fatal("expected ordinary Start keys before threshold")
	}
	s.tick(a, 1)
	s.tick(both, 3000)
	if s.d.sleep.queued {
		t.Fatal("interrupted hold triggered sleep")
	}
	s.tick(both, 5_000_000)
	if !s.d.sleep.queued || s.d.sleep.flight {
		t.Fatal("sleep did not wait for outstanding keyboard packet")
	}
	s.d.event(in1, complete)
	if got := dmaBytes(keysAddr, 16); got[15] != 0x80 || got[4] != 0xc0 {
		t.Fatalf("sleep and Start keys: %x", got)
	}
	s.d.event(in1, complete)
	if got := dmaBytes(keysAddr, 16); got[15] != 0 || got[4] != 0xc0 {
		t.Fatalf("sleep release: %x", got)
	}
	s.d.event(in1, complete)
	s.tick(both, 6_000_000)
	if s.d.busy || s.d.sleep.queued {
		t.Fatal("continuous hold repeated sleep")
	}
	s.tick(0, 3000)
	s.tick(both, 3000)
	s.tick(both, 5_000_000)
	if !s.d.sleep.queued {
		t.Fatal("second hold did not rearm")
	}
}

func TestStartHoldWrapAndMapping(t *testing.T) {
	var h startHold
	w := wiring{}
	w.pins[7] = 27
	const pressed = 1<<27 | 1<<3
	if h.sample(&w, pressed, 0) || h.sample(&w, pressed, 5_000_000) {
		t.Fatal("unassigned Start triggered sleep")
	}
	w.pins[15] = 3
	start := ^uint32(0) - 100
	if h.sample(&w, pressed, start) || h.sample(&w, pressed, start+4_999_999) ||
		!h.sample(&w, pressed, start+5_000_000) {
		t.Fatal("hold across timer wrap")
	}
	if !bytes.HasSuffix(hidReport[:], []byte{0x05, 1, 0x09, 0x80, 0xa1, 1, 0x09, 0x82, 0x95, 1, 0x81, 2, 0xc0}) {
		t.Fatal("missing System Sleep descriptor")
	}
}
