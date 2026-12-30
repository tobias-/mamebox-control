package firmware

import (
	"math/bits"
	"strconv"
	"strings"
)

// Each player has up, down, left, right, 1, 2, 3 and start, in that order.
// USB keyboard page 0x07, including the two left-hand modifiers.
var keys = [16]byte{
	0x52, 0x51, 0x50, 0x4f, 0xe0, 0xe2, 0x2c, 0x1e, // arrows, Ctrl, Alt, Space, 1
	0x15, 0x09, 0x07, 0x0a, 0x04, 0x16, 0x14, 0x1f, // R F D G, A S Q, 2
}

type report [16]byte

func (r *report) press(usage byte) {
	if usage >= 0xe0 {
		r[0] |= 1 << (usage - 0xe0)
	} else {
		r[1+usage/8] |= 1 << (usage % 8)
	}
}

type wiring struct {
	pins      [16]uint8
	mask, low uint32
	debounce  uint32 // microseconds
	probe     bool
}

const header = uint32(1<<28-1) &^ 3 // GPIO2..27, leave ID EEPROM pins alone

// Signals in physical J8 pin order. Pin 6 is the shared ground.
const daughterboard uint32 = 1<<4 | 1<<14 | 1<<15 | 1<<17 | 1<<18 | 1<<27 | 1<<22 |
	1<<23 | 1<<24 | 1<<25 | 1<<8 | 1<<13 | 1<<19 | 1<<26

func parseWiring(cmdline string) (w wiring, ok bool) {
	w.debounce = 2500
	var mapping string
	for field := range strings.FieldsSeq(cmdline) {
		name, value, _ := strings.Cut(field, "=")
		switch name {
		case "mamebox":
			if mapping != "" {
				log.Error().Msg("Duplicate mamebox mapping")
				return w, false
			}
			mapping = value
		case "debounce_us":
			n, err := strconv.ParseUint(value, 10, 32)
			if err != nil || n > 20000 {
				log.Error().Msg("Debounce must be between 0 and 20000 microseconds")
				return w, false
			}
			w.debounce = uint32(n)
		}
	}
	if mapping == "probe" || mapping == "probe-all" {
		w.mask = daughterboard
		if mapping == "probe-all" {
			w.mask = header
		}
		w.low, w.probe = w.mask, true
		log.Debug().Uint32("gpio_mask", w.mask).Msg("Selected probe inputs")
		return w, true
	}
	pins := strings.Split(mapping, ",")
	if len(pins) != len(w.pins) {
		log.Error().Int("slots", len(pins)).Msg("Expected 16 control slots in mamebox mapping")
		return w, false
	}
	for i, s := range pins {
		if s == "-" {
			continue // leave this control unassigned without shifting later keys
		}
		if len(s) < 2 || (s[0] != 'H' && s[0] != 'L') {
			log.Error().Int("slot", i).Msg("Expected L or H followed by a GPIO number")
			return w, false
		}
		pin, err := strconv.ParseUint(s[1:], 10, 8)
		bit := uint32(1) << pin
		if err != nil || header&bit == 0 || w.mask&bit != 0 {
			log.Error().Int("slot", i).Msg("Invalid or duplicate GPIO in mapping")
			return w, false
		}
		// BCM2 and 3 have physical pull-ups on the Pi.
		if s[0] == 'H' && pin < 4 {
			log.Error().Int("slot", i).Uint8("gpio", uint8(pin)).Msg("GPIO has a fixed pull-up")
			return w, false
		}
		w.pins[i] = uint8(pin)
		w.mask |= bit
		if s[0] == 'L' {
			w.low |= bit
		}
		log.Debug().Int("slot", i).Uint8("gpio", uint8(pin)).Bool("active_low", s[0] == 'L').
			Msg("Mapped control")
	}
	if w.mask == 0 {
		log.Error().Msg("No controls assigned")
		return w, false
	}
	return w, true
}

func (w *wiring) encode(pressed uint32) (r report) {
	for i, pin := range w.pins {
		if pin != 0 && pressed&(1<<pin) != 0 {
			r.press(keys[i])
		}
	}
	return r
}

// Eager debounce. Each edge is accepted immediately, then only that contact
// is locked out. Re-evaluate the level at expiry, even without a new edge.
type scanner struct {
	pressed, locked uint32
	since           [28]uint32
}

func (s *scanner) sample(w *wiring, levels, now uint32) bool {
	for m := s.locked; m != 0; m &= m - 1 {
		pin := bits.TrailingZeros32(m)
		if now-s.since[pin] >= w.debounce {
			s.locked &^= 1 << pin
		}
	}
	raw := (levels ^ w.low) & w.mask
	changed := (raw ^ s.pressed) &^ s.locked
	if changed == 0 {
		return false
	}
	s.pressed ^= changed
	s.locked |= changed
	for m := changed; m != 0; m &= m - 1 {
		s.since[bits.TrailingZeros32(m)] = now
	}
	log.Trace().Uint32("at_us", now).Uint32("changed", changed).Uint32("pressed", s.pressed).
		Msg("Accepted switch changes")
	return true
}

// Require a stable, single contact and a return to neutral between setup
// steps. A diagonal must not be interpreted as two successive assignments.
type probe struct {
	candidate, since uint32
	held             bool
}

func (p *probe) sample(pressed, now uint32) (report, bool) {
	if pressed != p.candidate {
		p.candidate, p.since = pressed, now
		return report{}, false
	}
	if now-p.since < 15000 || p.held == (pressed != 0) {
		return report{}, false
	}
	if pressed == 0 {
		p.held = false
		log.Debug().Uint32("at_us", now).Msg("Probe returned to neutral")
		return report{}, true
	}
	if bits.OnesCount32(pressed) != 1 {
		return report{}, false
	}
	p.held = true
	var r report
	pin := bits.TrailingZeros32(pressed)
	log.Debug().Uint32("at_us", now).Int("gpio", pin).Msg("Probe identified switch")
	r.press(byte(4 + pin - 2)) // GPIO2..27 => A..Z
	return r, true
}
