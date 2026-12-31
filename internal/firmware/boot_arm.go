//go:build tamago && arm

package firmware

import "github.com/tobias-/mamebox-control/internal/firmwareimage"

const (
	power        = 0x20100000
	resetControl = power + 0x1c
	watchdog     = power + 0x24
	password     = 0x5a000000
)

// BCM2835 power manager, full reset. Same programming sequence as
// drivers/watchdog/bcm2835_wdt.c, with 65536 ticks per second.
func armReset(ticks uint32) {
	write32(watchdog, password|ticks)
	write32(resetControl, password|read32(resetControl)&^0x30|0x20)
}
func stopWatchdog() { write32(resetControl, password|0x102) }
func reboot() {
	write32(devCtl, softDisconnect)
	armReset(6554)
	for {
	}
}

func chainload(src *byte, size uint32)

func (p *panel) selectFirmware() {
	v, ok := p.settings.(*volume)
	if !ok {
		return
	}
	img := p.boot.choose(v, read32(firmwareimage.Load+firmwareimage.Handoff))
	if img != nil {
		if le.Uint32(img[firmwareimage.Handoff:])&trialFlag != 0 {
			armReset(15 << 16)
		}
		chainload(&img[0], uint32(len(img)))
	}
	if p.boot.trial {
		armReset(15 << 16)
	}
}
