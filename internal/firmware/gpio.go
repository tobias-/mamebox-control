package firmware

const (
	gpio     = 0x20200000
	levels   = gpio + 0x34
	pullDown = 1
	pullUp   = 2
)

func setPull(mask, mode uint32) {
	if mask == 0 {
		return
	}
	// BCM2835 GPPUD + GPPUDCLK0, allowing at least 150 clocks at each step.
	write32(gpio+0x94, mode)
	waitUS(3)
	write32(gpio+0x98, mask)
	waitUS(3)
	write32(gpio+0x94, 0)
	write32(gpio+0x98, 0)
}

func setupGPIO(w *wiring) {
	for pin := uint32(2); pin <= 27; pin++ {
		if w.mask&(1<<pin) != 0 {
			fsel := gpio + 4*(pin/10)
			write32(fsel, read32(fsel)&^(7<<(3*(pin%10))))
		}
	}
	setPull(w.mask&^w.low, pullDown)
	setPull(w.low, pullUp)
	waitUS(2000)
	log.Info().Bool("probe", w.probe).Uint32("gpio_mask", w.mask).Msg("GPIO inputs ready")
	log.Debug().Uint32("pull_up", w.low).Uint32("pull_down", w.mask&^w.low).Msg("Applied GPIO pulls")
}
