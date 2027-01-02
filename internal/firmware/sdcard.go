//go:build tamago && arm

package firmware

// BCM2835 EMMC (SDHCI), 32-bit register accesses and single-block
// PIO. Service USB during setup saves and firmware updates.
const (
	sd       = 0x20300000
	sdBlock  = sd + 4
	sdArg    = sd + 8
	sdCmd    = sd + 0xc
	sdResp   = sd + 0x10
	sdData   = sd + 0x20
	sdStatus = sd + 0x24
	sdCtl0   = sd + 0x28
	sdCtl1   = sd + 0x2c
	sdIRQ    = sd + 0x30
	sdMask   = sd + 0x34
	sdEnable = sd + 0x38
)

type sdCard struct {
	service      func(uint32)
	highCapacity bool
}

func (c *sdCard) wait(reg, mask, want uint32) bool {
	start := micros()
	for {
		r := read32(reg)
		if reg == sdIRQ && r&0xffff8000 != 0 {
			return false
		}
		if r&mask == want {
			return true
		}
		now := micros()
		if now-start > 500000 {
			return false
		}
		if c.service != nil {
			c.service(now)
		}
	}
}

func (c *sdCard) clock(div uint32) bool {
	// SDHCI 3.0 splits the 10-bit divisor across bits 15:8 and 7:6.
	write32(sdCtl1, read32(sdCtl1)&^4)
	waitUS(50)
	cfg := uint32(12<<16|1) | (div&255)<<8 | (div&768)>>2
	write32(sdCtl1, cfg)
	waitUS(50)
	if !c.wait(sdCtl1, 2, 2) {
		return false
	}
	write32(sdCtl1, cfg|4)
	waitUS(2000)
	return true
}

func (c *sdCard) command(index, arg, flags uint32) (uint32, bool) {
	if !c.wait(sdStatus, 3, 0) {
		return 0, false
	}
	write32(sdIRQ, ^uint32(0))
	write32(sdArg, arg)
	write32(sdCmd, index<<24|flags)
	if !c.wait(sdIRQ, 1, 1) {
		return 0, false
	}
	response := read32(sdResp)
	write32(sdIRQ, 1)
	if flags&(3<<16) == 3<<16 && !c.wait(sdIRQ, 2, 2) {
		return 0, false
	}
	return response, true
}

func (c *sdCard) init() bool {
	// Restart from CMD0 on any failure, including a lost ACMD6 reply.
	return c.initWidth(true) || c.initWidth(false)
}

func (c *sdCard) initWidth(wide bool) bool {
	// Power device 0, the onboard SD controller. Route only the six
	// dedicated SD contacts to ALT3. GPIO47 is the adjacent ACT LED.
	write32(message+20, 0)
	write32(message+24, 3)
	if n, ok := property(message, 0x28001, 8); !ok || n != 8 || read32(message+24)&3 != 1 {
		return false
	}
	write32(gpio+0x10, read32(gpio+0x10)|0x3f<<24)
	write32(gpio+0x14, read32(gpio+0x14)|0xfff)
	write32(gpio+0x94, pullUp)
	waitUS(3)
	write32(gpio+0x9c, 0x3e<<16) // CMD and DAT0..3
	waitUS(3)
	write32(gpio+0x94, 0)
	write32(gpio+0x9c, 0)

	write32(sdCtl1, 1<<24)
	waitUS(100)
	if !c.wait(sdCtl1, 7<<24, 0) {
		return false
	}
	write32(sdCtl0, 0xf<<8) // 3.3 V, one data line
	write32(sdEnable, 0)
	write32(sdMask, ^uint32(0))
	if !c.clock(512) {
		return false
	} // 100..250 MHz divided by 1024
	if _, ok := c.command(0, 0, 0); !ok {
		return false
	}
	r, ok := c.command(8, 0x1aa, sdR1)
	if !ok || r&0xfff != 0x1aa {
		return false
	}
	start := micros()
	for {
		if _, ok := c.command(55, 0, sdR1); !ok {
			return false
		}
		ocr, ok := c.command(41, 0x40ff8000, 2<<16)
		if !ok || micros()-start > 1500000 {
			return false
		}
		if ocr>>31 != 0 {
			c.highCapacity = ocr&(1<<30) != 0
			break
		}
		waitUS(5000)
	}
	if _, ok := c.command(2, 0, 1<<16|1<<19); !ok {
		return false
	}
	r, ok = c.command(3, 0, sdR1)
	rca := r & 0xffff0000
	if !ok || rca == 0 || !c.clock(16) {
		return false
	}
	r, ok = c.command(7, rca, sdR1|1<<16)
	if !ok || r&0xfff9a008 != 0 {
		return false
	}
	if !c.highCapacity {
		r, ok = c.command(16, 512, sdR1)
		if !ok || r&0xfff9a008 != 0 {
			return false
		}
	}
	if wide {
		if !selectWideBus(rca, c.command) {
			return false
		}
		write32(sdCtl0, read32(sdCtl0)|1<<1) // HCTL_DWIDTH
		var probe sector
		return c.read(0, &probe)
	}
	return true
}

func (c *sdCard) read(lba uint32, data *sector) bool  { return c.transfer(lba, data, false) }
func (c *sdCard) write(lba uint32, data *sector) bool { return c.transfer(lba, data, true) }

func (c *sdCard) transfer(lba uint32, data *sector, write bool) bool {
	if c.service != nil {
		c.service(micros())
	}
	if !c.highCapacity {
		if lba > ^uint32(0)/512 {
			return false
		}
		lba *= 512
	}
	index, flags, ready := uint32(17), uint32(sdR1|1<<21|1<<4), uint32(1<<5)
	if write {
		index, flags, ready = 24, sdR1|1<<21, 1<<4
	}
	write32(sdBlock, 1<<16|512)
	r, ok := c.command(index, lba, flags)
	if !ok || r&0xfff9a008 != 0 || !c.wait(sdIRQ, ready, ready) {
		return false
	}
	write32(sdIRQ, ready)
	for i := 0; i < len(data); i += 4 {
		if write {
			write32(sdData, le.Uint32(data[i:]))
		} else {
			le.PutUint32(data[i:], read32(sdData))
		}
	}
	return c.wait(sdIRQ, 2, 2) && c.wait(sdStatus, 2, 0)
}
