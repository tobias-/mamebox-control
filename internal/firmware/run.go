//go:build tamago

package firmware

// Run scans the arcade controls and services the USB device indefinitely.
func Run() {
	initLED()
	log.Info().Msg("Starting MAMEbox")
	w, ok := parseWiring(commandLine())
	if !ok {
		fault(2)
	}
	setupGPIO(&w)
	if !usbPower() {
		log.Error().Msg("USB power request failed")
		fault(3)
	}
	log.Debug().Msg("USB power enabled")
	var usb controller
	if !usb.init() {
		fault(4)
	}
	if w.probe {
		log.Info().Msg("Starting wiring probe")
		discover(&usb, w.mask)
	}

	log.Info().Uint32("debounce_us", w.debounce).Msg("Starting gameplay scan")
	// The entire play loop runs on one core. No fixed scan period, log I/O,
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
