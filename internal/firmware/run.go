//go:build tamago

package firmware

// Run scans the arcade controls and services the USB device indefinitely.
func Run() {
	initLED()
	cmdline := commandLine()
	log.configure(cmdline)
	log.Info().Msg("Starting MAMEbox")
	w, ok := parseWiring(cmdline)
	if ok {
		setupGPIO(&w)
	}
	if !usbPower() {
		log.Error().Msg("USB power request failed")
		fault(3)
	}
	log.Debug().Msg("USB power enabled")
	usb := controller{logs: &log}
	if !usb.init() {
		fault(4)
	}
	if !ok {
		// Keep the TTY available for configuration errors without sampling
		// an invalid map or blocking USB during the two-flash fault code.
		start := micros()
		for {
			now := micros()
			usb.poll(now)
			elapsed := now - start
			if elapsed >= 1800000 {
				start = now
			}
			led(elapsed < 120000 || elapsed >= 300000 && elapsed < 420000)
		}
	}
	if w.probe {
		log.Info().Msg("Starting wiring probe")
		discover(&usb, w.mask)
	}

	log.Info().Uint32("debounce_us", w.debounce).Msg("Starting gameplay scan")
	// The entire play loop runs on one core. No fixed scan period,
	// heap allocations, sleeping, goroutines or waiting for the host to poll.
	var panel scanner
	for {
		now := micros()
		if panel.sample(&w, read32(levels), now) {
			usb.update(w.encode(panel.pressed))
		}
		usb.poll(now)
	}
}

// The pull-ups stay enabled throughout discovery. Each closure grounds a line.
func discover(usb *controller, mask uint32) {
	var p probe
	for {
		now := micros()
		usb.poll(now)
		if r, changed := p.sample(^read32(levels)&mask, now); changed {
			usb.update(r)
		}
	}
}
