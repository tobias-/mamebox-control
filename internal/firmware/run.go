//go:build tamago && !bootselector

package firmware

import "github.com/tobias-/mamebox-control/internal/firmwareimage"

// Run scans the arcade controls and services the USB device indefinitely.
func Run() {
	initLED()
	cmdline := commandLine()
	log.configure(cmdline)
	log.Info().Msg("Starting MAMEbox. Type setup and press Enter to map the controls")
	var card blockDevice
	var sd sdCard
	if sd.init() {
		card = &sd
	}
	p := bootPanel(cmdline, card)
	if v, ok := p.settings.(*volume); ok {
		p.boot.attach(v, read32(firmwareimage.Load+firmwareimage.Handoff))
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
	sd.service = func(now uint32) { p.serviceIO(&usb, now) }
	if p.boot.vol != nil {
		p.boot.vol.poll = func() { p.serviceIO(&usb, micros()) }
	}
	if p.w.probe {
		log.Info().Msg("Starting wiring probe")
	} else if p.w.mask != 0 {
		log.Info().Uint32("debounce_us", p.w.debounce).Msg("Starting gameplay scan")
	}
	for {
		usb.poll(p.scan(&usb, micros()))
	}
}
