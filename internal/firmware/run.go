//go:build tamago

package firmware

// Run scans the arcade controls and services the USB device indefinitely.
func Run() {
	initLED()
	cmdline := commandLine()
	log.configure(cmdline)
	log.Info().Msg("Starting MAMEbox. Type setup and press Enter to map the controls")
	var card blockDevice
	var sd sdCard
	if sd.init() {
		var reason string
		card, reason = prepareCard(&sd)
		if reason != "" {
			log.Warn().Msg(reason)
		}
	}
	p := bootPanel(cmdline, card)
	if !usbPower() {
		log.Error().Msg("USB power request failed")
		fault(3)
	}
	log.Debug().Msg("USB power enabled")
	usb := controller{logs: &log}
	if !usb.init() {
		fault(4)
	}
	sd.usb = &usb
	if p.w.probe {
		log.Info().Msg("Starting wiring probe")
	} else if p.w.mask != 0 {
		log.Info().Uint32("debounce_us", p.w.debounce).Msg("Starting gameplay scan")
	}
	for {
		now := micros()
		p.scan(&usb, card, now)
		usb.poll(now)
	}
}
