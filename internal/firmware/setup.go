//go:build !bootselector

package firmware

import (
	"math/bits"
	"strconv"
	"strings"
)

// A setup session owns the switches until save, cancel or disconnect.
// The live mapping stays intact while the candidate is being built.
type panel struct {
	lastStat     uint32
	haveStat     bool
	transfer     *upload
	boot         bootManager
	w            wiring
	play         scanner
	probe        probe
	setup        wizard
	warning      faultSignal
	waitRelease  bool
	servicedIO   bool
	storageError string
	settings     mapStore
}

func bootPanel(cmdline string, card blockDevice) panel {
	w, ok := parseWiring(cmdline)
	if !ok {
		w = wiring{debounce: 2500}
	}
	p := panel{w: w}
	var f mapFile
	if card == nil {
		p.storageError = "SD unavailable. Check the card and reboot."
	} else {
		p.settings, p.storageError = prepareCard(card)
		if p.storageError == "" {
			p.storageError = f.load(p.settings)
		}
	}
	if p.storageError != "" {
		log.Warn().Msg(p.storageError)
	} else if f.version != 0 {
		p.w = f.pins.wiring(w.debounce)
		log.Info().Msg("Loaded MAMEBOX.CFG")
	}
	if p.w.mask != 0 {
		setupGPIO(&p.w)
	}
	return p
}

type wizard struct {
	mask, used       uint32
	pins             pinMap
	slot             int
	raw, since, held uint32
	neutral          bool
	lastActivity     uint32
}

var controls = [...]string{"Up", "Down", "Left", "Right", "Button 1", "Button 2", "Button 3", "Start"}

func (z *wizard) optional(i int) bool {
	return z.mask == daughterboard && (i == 6 || i == 14)
}

func (z *wizard) prompt() string {
	if z.slot == len(z.pins) {
		var b strings.Builder
		b.WriteString("Check BCM GPIO numbers in control order (Up Down Left Right B1 B2 B3 Start):")
		for i, pin := range z.pins {
			if i == 0 {
				b.WriteString("\r\nP1:")
			}
			if i == 8 {
				b.WriteString("\r\nP2:")
			}
			b.WriteByte(' ')
			if pin == 0 {
				b.WriteByte('-')
			} else {
				b.WriteString(strconv.Itoa(int(pin)))
			}
		}
		b.WriteString("\r\nType save to write to SD, undo to retry, or cancel.\r\n")
		return b.String()
	}
	return "Player " + strconv.Itoa(1+z.slot/8) + " - press and release " + controls[z.slot%8] + " alone.\r\n"
}

func (z *wizard) retry(reason string) string {
	z.held, z.neutral = 0, false
	return reason + " Release all controls.\r\n" + z.prompt()
}

func (z *wizard) undo() string {
	if z.slot > 0 {
		z.slot--
		if z.optional(z.slot) {
			z.slot--
		}
		z.used &^= 1 << z.pins[z.slot]
		z.pins[z.slot] = 0
	}
	return z.retry("Retrying.")
}

// Require a stable press and release. A diagonal, even one that starts
// with a clean single direction, invalidates the entire gesture.
func (z *wizard) sample(raw, now uint32) string {
	if z.slot == len(z.pins) {
		return ""
	}
	if raw != z.raw {
		z.raw, z.since = raw, now
	}
	if raw != 0 && z.neutral && (bits.OnesCount32(raw) != 1 || z.held != 0 && raw != z.held) {
		return z.retry("More than one switch detected.")
	}
	if now-z.since < 15000 {
		return ""
	}
	if raw == 0 {
		z.neutral = true
		if z.held == 0 {
			return ""
		}
		pin := bits.TrailingZeros32(z.held)
		z.pins[z.slot] = uint8(pin)
		z.used |= z.held
		z.held = 0
		z.slot++
		if z.optional(z.slot) {
			z.slot++
		}
		z.lastActivity = now
		return "GPIO " + strconv.Itoa(pin) + " recorded.\r\n" + z.prompt()
	}
	if !z.neutral || z.held != 0 {
		return ""
	}
	if raw&z.used != 0 {
		return z.retry("GPIO " + strconv.Itoa(bits.TrailingZeros32(raw)) + " is already assigned.")
	}
	z.held = raw
	z.lastActivity = now
	return ""
}

const setupHelp = "Type setup for two buttons per player, or setup 3 for three. During setup use undo, cancel or save.\r\nType stat for GPIO levels and changes since the previous stat. Type monitor to watch changes with keys muted. Any command stops.\r\nFirmware: version, history, upload, rollback, cancel, reboot.\r\n"

func (p *panel) finish(s *serialPort, msg string) {
	s.interactive = false
	p.setup = wizard{}
	p.play, p.probe = scanner{}, probe{}
	p.waitRelease = true
	if p.w.mask != 0 {
		setupGPIO(&p.w)
	}
	if s.dtr && !s.failed {
		s.reply = msg
	}
}

func (p *panel) configure(d *controller, now uint32) {
	s, z := &d.serial, &p.setup
	cmd := s.cmd
	s.cmd = 0
	if z.mask == 0 {
		if cmd == cmdMonitor {
			d.sleep = startHold{}
			d.update(report{})
			p.play, p.probe = scanner{}, probe{}
			p.waitRelease = true
			high := read32(levels)
			s.watch = pinMonitor{active: true, previous: high, reported: high}
			s.reply = "Monitoring GPIO 2-27. Any command, Ctrl+C or Escape stops.\r\n"
			return
		}
		if cmd == cmdStat {
			s.reply = p.pinStatus(read32(levels))
			return
		}
		if cmd != cmdSetup && cmd != cmdSetup3 {
			if cmd != 0 {
				s.reply = setupHelp
			}
			return
		}
		if p.storageError != "" {
			s.reply = p.storageError + " Setup unavailable.\r\n"
			return
		}
		d.sleep = startHold{}
		d.update(report{}) // release any held keys before taking over inputs
		if p.w.mask == 0 {
			p.warning = faultSignal{}
			led(d.configuration != 0)
		}
		s.interactive = true
		z.mask = daughterboard
		if cmd == cmdSetup3 {
			z.mask = header
		}
		setupGPIO(&wiring{probe: true, low: z.mask, mask: z.mask})
		z.lastActivity, z.since = now, now
		s.reply = "Setup started. Center both sticks and release all switches. Type undo or cancel as needed.\r\n" + z.prompt()
		return
	}
	if !s.interactive || !s.dtr || s.failed || cmd == cmdCancel || now-z.lastActivity >= 120000000 {
		p.finish(s, "Setup cancelled. Mapping unchanged.\r\n")
		return
	}
	// A key echo can still be in flight when Enter arrives.
	if s.reply != "" || (s.sendingReply && !s.echoing) {
		return
	}
	high := read32(levels)
	raw := ^high & z.mask
	if cmd != 0 {
		z.lastActivity = now
		switch cmd {
		case cmdStat:
			s.reply = p.pinStatus(high) + z.prompt()
		case cmdUndo:
			s.reply = z.undo()
		case cmdSave:
			if z.slot != len(z.pins) {
				s.reply = "Finish every control first.\r\n" + z.prompt()
			} else if raw != 0 {
				s.reply = "Release all switches and type save again.\r\n"
			} else if p.settings == nil {
				s.reply = "SD unavailable. Type cancel and check the card.\r\n"
			} else if reason := saveMap(p.settings, z.pins); reason != "" {
				s.reply = reason + " Mapping not applied. Type save to retry or cancel.\r\n"
			} else {
				p.w = z.pins.wiring(p.w.debounce)
				p.finish(s, "Saved and verified MAMEBOX.CFG. MAME controls are active.\r\n")
			}
		default:
			s.reply = z.prompt()
			if z.slot < len(z.pins) {
				s.reply = setupHelp + s.reply
			}
		}
		return
	}
	s.reply = z.sample(raw, now)
}

// Poll while the SD driver or image verifier is busy without reentering
// setup or filesystem code.
func (p *panel) serviceIO(d *controller, now uint32) {
	p.servicedIO = true
	if p.setup.mask == 0 {
		p.gameplay(d, now)
	}
	d.poll(now)
}

func (p *panel) scan(d *controller, now uint32) uint32 {
	if p.boot.confirming() && p.boot.vol != nil {
		trial := p.boot.trial
		p.boot.confirm(now, d.hidOK && d.configuration == 1 && !d.halted && !d.serial.failed && p.storageError == "")
		if trial && !p.boot.trial {
			if rows, ok := p.boot.historyRows(); ok {
				p.boot.saveHistory(rows)
			}
		}
	}
	if p.setup.mask == 0 && (d.serial.z != nil || p.transfer != nil || d.serial.cmd != 0 || p.boot.restarting || d.serial.draining) {
		p.updates(&d.serial, now)
	}
	// USB can receive a new command while updates is writing to the SD
	// card. Leave firmware commands for the next scan.
	if p.setup.mask != 0 || (d.serial.cmd != 0 && d.serial.cmd <= cmdHelp) {
		p.configure(d, now)
	}
	// A nested poll may have recorded a newer switch edge or HID
	// submission. Reusing the old time would look like a timer wrap.
	if p.servicedIO {
		now = micros()
		p.servicedIO = false
	}
	if p.setup.mask == 0 {
		p.gameplay(d, now)
	}
	return now
}

func (p *panel) gameplay(d *controller, now uint32) {
	if m := &d.serial.watch; m.active {
		if d.serial.dtr && !d.serial.failed {
			m.sample(read32(levels), now, p.w.debounce)
			return
		}
		*m = pinMonitor{}
	}
	w := &p.w
	if w.mask == 0 {
		// Keep polling USB while the console is available to repair the map.
		led(p.warning.light(2, now))
		return
	}
	pins := read32(levels)
	if p.waitRelease {
		p.waitRelease = (pins^w.low)&w.mask != 0
		return
	}
	if w.probe {
		if r, changed := p.probe.sample(^pins&w.mask, now); changed {
			d.update(r)
		}
		return
	}
	if p.play.sample(w, pins, now) {
		d.update(w.encode(p.play.pressed))
	}
	// Check elapsed time even on scans with no new edges.
	if d.configuration == 1 && d.sleep.sample(w, p.play.pressed, now) {
		d.sleep.queued, d.pending = true, true
	}
}
