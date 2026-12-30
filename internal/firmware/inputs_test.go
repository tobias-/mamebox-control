package firmware

import (
	"math/bits"
	"strings"
	"testing"

	"github.com/rs/zerolog"
)

const example = "mamebox=H4,L17,H27,L22,H5,L6,H13,L19,H26,L18,H23,L24,H25,L12,H16,L20"

func TestMapping(t *testing.T) {
	w, ok := parseWiring("console=tty0 " + example + " debounce_us=0\n")
	if !ok || w.debounce != 0 || bits.OnesCount32(w.mask) != 16 || bits.OnesCount32(w.low) != 8 {
		t.Fatal(w)
	}
	w, ok = parseWiring("mamebox=probe-all")
	if !ok || !w.probe || w.mask != header || w.low != header {
		t.Fatal(w)
	}
	for _, invalid := range []string{"", "mamebox=", "mamebox=" + strings.Repeat("-,", 15) + "-", example + ",H8", example + " debounce_us=-1", example + " debounce_us=20001", example + " mamebox=probe"} {
		if _, ok := parseWiring(invalid); ok {
			t.Error("accepted", invalid)
		}
	}
	for _, replace := range []string{"L17", "H17", "H0", "L1", "H2", "H3", "L28", "H32", "H256", "X9", "H", ""} {
		if _, ok := parseWiring(strings.Replace(example, "H4", replace, 1)); ok {
			t.Error("accepted", replace)
		}
	}
}

func TestAllSwitchCombinations(t *testing.T) {
	// Independent expected wire positions, ordered by physical control.
	positions := [...]uint{90, 89, 88, 87, 0, 2, 52, 38, 29, 17, 15, 18, 12, 30, 28, 39}
	w, ok := parseWiring(example)
	if !ok {
		t.Fatal("bad fixture")
	}
	var s scanner
	for state := range 1 << 16 {
		// Gray code traverses every state, changing only one contact per step.
		held := state ^ (state >> 1)
		levels := w.low | 1<<31 // unrelated GPIO noise
		var want report
		for i, pos := range positions {
			if held&(1<<i) != 0 {
				levels ^= 1 << w.pins[i]
				want[pos/8] |= 1 << (pos % 8)
			}
		}
		if s.sample(&w, levels, uint32(state)*2500) != (state != 0) {
			t.Fatalf("change at %04x", held)
		}
		if got := w.encode(s.pressed); got != want {
			t.Fatalf("switches %04x: got %x want %x", held, got, want)
		}
	}
}

func TestIndependentDebounceAndTimerWrap(t *testing.T) {
	w, _ := parseWiring(example)
	var s scanner
	start := ^uint32(0) - 100
	first, second := uint32(1<<w.pins[0]), uint32(1<<w.pins[15])
	for _, step := range []struct{ dt, raw, want uint32 }{
		{0, first, first}, {50, 0, first}, {55, second, first | second},
		{200, first, first | second}, {2499, second, first | second},
		{2500, second, second}, {2555, 0, 0},
		{5001, w.mask, w.mask &^ second}, {5055, w.mask, w.mask}, {7555, 0, 0},
	} {
		s.sample(&w, step.raw^w.low, start+step.dt)
		if s.pressed != step.want {
			t.Fatalf("after %d us got %x, want %x", step.dt, s.pressed, step.want)
		}
	}
}

// Synthetic assignment in wiring-table order. The panel test determines
// the actual order. Both players' third button positions are left empty.
const twoButtons = "mamebox=L14,L4,L15,L18,L17,L27,-,L23,L22,L24,L25,L8,L13,L19,-,L26"

func TestDaughterboardPullUps(t *testing.T) {
	for _, cmdline := range []string{"mamebox=probe", twoButtons} {
		w, ok := parseWiring(cmdline)
		if !ok || w.probe != (cmdline == "mamebox=probe") {
			t.Fatal(cmdline)
		}
		var want uint32
		for _, pin := range []uint{14, 4, 15, 18, 17, 27, 23, 22, 24, 25, 8, 13, 19, 26} {
			want |= 1 << pin
		}
		registers = map[uint32]uint32{gpio: ^uint32(0), gpio + 4: ^uint32(0), gpio + 8: ^uint32(0)}
		pullMasks = [3]uint32{}
		setupGPIO(&w)
		if pullMasks != [3]uint32{0, 0, want} || w.mask != want || w.low != want {
			t.Fatalf("%s: wrong pull configuration %x, expected %x", cmdline, pullMasks, want)
		}
		for pin := uint32(0); pin < 30; pin++ {
			mode := read32(gpio+4*(pin/10)) >> (3 * (pin % 10)) & 7
			if (want&(1<<pin) != 0 && mode != 0) || (want&(1<<pin) == 0 && mode != 7) {
				t.Fatalf("GPIO%d: unexpected mode %d", pin, mode)
			}
		}
	}
}

func TestTwoButtonRollover(t *testing.T) {
	w, ok := parseWiring(twoButtons)
	if !ok {
		t.Fatal("two-button map rejected")
	}
	// Expected HID bit positions include both Starts but exclude Space and Q.
	positions := [...]uint{90, 89, 88, 87, 0, 2, 38, 29, 17, 15, 18, 12, 30, 39}
	lines := [...]uint{14, 4, 15, 18, 17, 27, 23, 22, 24, 25, 8, 13, 19, 26}
	var s scanner
	for state := range 1 << len(lines) {
		registers[levels] = daughterboard
		var want report
		for i, line := range lines {
			if state&(1<<i) != 0 {
				registers[levels] &^= 1 << line
				pos := positions[i]
				want[pos/8] |= 1 << (pos % 8)
			}
		}
		s.sample(&w, read32(levels), uint32(state)*2500)
		if got := w.encode(s.pressed); got != want {
			t.Fatalf("switches %04x: got %x want %x", state, got, want)
		}
	}
}

func TestProbe(t *testing.T) {
	for pin := uint(2); pin <= 27; pin++ {
		var p probe
		bit := uint32(1) << pin
		pair := bit | uint32(1)<<(pin^1)
		var want report
		want.press(byte(4 + pin - 2))
		for _, step := range []struct {
			now, raw uint32
			changed  bool
			want     report
		}{
			{0, bit, false, report{}},
			{14999, bit, false, report{}},
			{15000, bit, true, want},
			{16000, pair, false, report{}},
			{32000, pair, false, report{}},
			{33000, 0, false, report{}},
			{48000, 0, true, report{}},
			{50000, pair, false, report{}},
			{65000, pair, false, report{}},
		} {
			if got, changed := p.sample(step.raw, step.now); got != step.want || changed != step.changed {
				t.Fatalf("pin %d at %d: changed=%v report=%x", pin, step.now, changed, got)
			}
		}
	}
}

func TestScanAllocations(t *testing.T) {
	useLogger(t, zerolog.Nop())
	w, _ := parseWiring(example)
	var s scanner
	var k keyboard
	var now uint32
	if n := testing.AllocsPerRun(1000, func() {
		now += 2500
		if s.sample(&w, ^s.pressed^w.low, now) {
			k.update(w.encode(s.pressed))
		}
	}); n != 0 {
		t.Errorf("allocations per change: %f", n)
	}
}
