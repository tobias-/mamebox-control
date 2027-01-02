package firmware

// BCM2835 Synopsys DWC2 in device mode, internal buffer DMA. EP0 handles
// control, EP1 the keyboard, EP2 CDC notifications and EP3 serial data.
// The CPU polls the interrupt status registers; no IRQ handler is installed.
const (
	busAlias   = 0x40000000
	core       = 0x20980000
	ahbConfig  = core + 0x08
	usbConfig  = core + 0x0c
	resetCtl   = core + 0x10
	interrupts = core + 0x14
	devConfig  = core + 0x800
	devCtl     = core + 0x804
	in0        = core + 0x900
	in1        = core + 0x920
	in2        = core + 0x940
	in3        = core + 0x960
	out3       = core + 0xb60
	devStatus  = core + 0x808
	fullSpeed  = 1
	out0       = core + 0xb00

	epInt          = 8
	epSize         = 0x10
	epDMA          = 0x14
	epActive       = 1 << 15
	epStall        = 1 << 21
	clearNAK       = 1 << 26
	setNAK         = 1 << 27
	data0          = 1 << 28
	disable        = 1 << 30
	enable         = 1 << 31
	onePacket      = 1 << 19
	complete       = 1
	setupDone      = 1 << 3
	busReset       = 1 << 12
	enumDone       = 1 << 13
	inEvent        = 1 << 18
	outEvent       = 1 << 19
	softDisconnect = 1 << 1
	addrMask       = 127 << 4

	// Private uncached memory below RamStart, clear of the mailbox. Never
	// change a packet after handing its storage to the DMA engine.
	rxAddr      = 0x22000
	txAddr      = 0x22100
	keysAddr    = 0x22200
	notifyAddr  = 0x22300
	logAddr     = 0x22400
	commandAddr = 0x22500 // two 512-byte OUT buffers
)

type controller struct {
	keyboard
	busy      bool
	hidOK     bool
	dataIN    bool
	more      []byte
	response  [2]byte // reusable storage for short control replies
	codingOUT bool
	speed     byte // 0 for high speed, 1 for full speed
	serial    serialPort
	logs      *serialLogger
}

func waitReg(reg, mask, value uint32) bool {
	start := micros()
	for current := read32(reg); current&mask != value; current = read32(reg) {
		if micros()-start > 10000 {
			log.Error().Uint32("register", reg).Uint32("mask", mask).
				Uint32("expected", value).Uint32("actual", current).Msg("USB register wait timed out")
			return false
		}
	}
	return true
}

func flush(cmd uint32) bool {
	write32(resetCtl, cmd)
	ok := waitReg(resetCtl, cmd&0x38, 0)
	waitUS(1)
	return ok
}

func (d *controller) init() bool {
	log.Debug().Msg("Resetting DWC2 controller")
	// USB boot can leave the PHY active and a transfer in progress.
	// Disconnect before resetting the core, then check AHB idle after reset.
	write32(core+0xe00, 0)
	waitUS(1000)
	write32(devCtl, softDisconnect)
	waitUS(50000)
	write32(ahbConfig, 0)
	write32(core+0x18, 0)
	// Force peripheral mode, 8-bit UTMI+ PHY, turnaround 9 clocks.
	// Allow the mode switch to settle on both sides of the reset.
	const phyMask = 1<<29 | 15<<10 | 3<<8 | 1<<6 | 3<<3
	cfg := read32(usbConfig)&^phyMask | 1<<30 | 9<<10
	write32(usbConfig, cfg)
	waitUS(120000)
	write32(resetCtl, 1)
	if !waitReg(resetCtl, 1, 0) {
		return false
	}
	waitUS(1000)
	if !waitReg(resetCtl, 1<<31, 1<<31) {
		return false
	}
	write32(usbConfig, cfg)
	waitUS(120000)
	if !waitReg(interrupts, 1, 0) {
		return false
	}
	log.Debug().Msg("DWC2 entered peripheral mode")
	write32(core+0xe00, 0) // ungate PHY
	write32(devCtl, softDisconnect)
	waitUS(40000)
	write32(devConfig, 2<<18) // high speed, address zero

	// FIFO sizes and starts are in 32-bit words. 512 RX, 64 EP0 IN,
	// 128 per dedicated TX FIFO for 512-byte high-speed bulk packets.
	write32(core+0x24, 512)
	write32(core+0x28, 64<<16|512)
	for i := uint32(0); i < 7; i++ {
		write32(core+0x104+i*4, 128<<16|(576+i*128))
	}
	write32(core+0x5c, 1472<<16|4080)
	write32(ahbConfig, 1<<5|1<<4) // DMA, wait for AXI writes
	if !flush(1<<4) || !flush(1<<5|16<<6) {
		return false
	}
	write32(core+0x810, complete|1<<2|1<<3) // IN completion, AHB error, timeout
	write32(core+0x814, complete|1<<2|setupDone)
	write32(core+0x81c, 0x09<<16|0x0f) // EP0/3 OUT + EP0..3 IN
	write32(interrupts, ^uint32(0))
	write32(core+0x18, busReset|enumDone|inEvent|outEvent)
	write32(devCtl, 0) // connect
	log.Info().Msg("USB device ready for enumeration")
	return true
}

func (d *controller) reset() {
	log.Debug().Msg("USB bus reset")
	// Keep the GPIO state across host resets, including buttons held
	// through enumeration. SET_CONFIGURATION schedules a fresh report.
	*d = controller{keyboard: keyboard{current: d.current}, logs: d.logs}
	for _, ep := range serialEPs {
		write32(ep, 0)
		write32(ep+epInt, ^uint32(0))
	}
	led(false)
	write32(devConfig, read32(devConfig)&^addrMask)
	write32(out0, setNAK)
	write32(in1, 0)
	if !flush(1<<5 | 16<<6) {
		fault(4)
	}
	write32(resetCtl, 1<<3) // flush IN token queue
	write32(in0+epInt, ^uint32(0))
	write32(out0+epInt, ^uint32(0))
	write32(in1+epInt, ^uint32(0))
	write32(in0, epActive) // EP0 MPS encoding 0 = 64
	receiveSetup()
}

func receiveSetup() {
	write32(out0+epSize, 1<<29|onePacket|8)
	write32(out0+epDMA, busAlias|rxAddr)
	write32(out0, enable|clearNAK|epActive)
}

func send(ep, addr uint32, data []byte) {
	for i := 0; i < len(data); i += 4 {
		var word uint32
		for j, b := range data[i:min(i+4, len(data))] {
			word |= uint32(b) << (j * 8)
		}
		write32(addr+uint32(i), word)
	}
	size := uint32(onePacket | len(data))
	if ep == in1 || ep == in2 {
		size |= 1 << 29 // one transaction per interrupt service interval
	}
	write32(ep+epSize, size)
	write32(ep+epDMA, busAlias|addr)
	write32(ep, read32(ep)&^(epStall|setNAK)|enable|clearNAK)
}

func (d *controller) configure() {
	d.hidOK = false
	if read32(in1)&enable != 0 {
		write32(in1, read32(in1)|setNAK|disable)
		if !waitReg(in1, enable, 0) || !flush(1<<5|1<<6) {
			fault(4)
		}
	}
	d.busy = false
	write32(in1+epInt, ^uint32(0))
	var ctl uint32
	if d.configuration != 0 {
		ctl = data0 | 1<<22 | 3<<18 | epActive | uint32(len(report{}))
		if d.halted {
			ctl |= epStall
		}
	}
	write32(in1, ctl)
	led(d.configuration != 0)
	log.Debug().Bool("halted", d.halted).Uint8("configuration", d.configuration).
		Msg("Configured HID interrupt endpoint")
}

func (d *controller) handleSetup() {
	a, b := read32(rxAddr), read32(rxAddr+4)
	d.more, d.codingOUT = nil, false
	s := setup{byte(a), byte(a >> 8), uint16(a >> 16), uint16(b), uint16(b >> 16)}
	log.Debug().Uint8("type", s.kind).Uint8("request", s.request).Uint16("value", s.value).
		Uint16("index", s.index).Uint16("length", s.length).Msg("USB control request")
	d.dataIN = s.kind&0x80 != 0 && s.length != 0
	data, what := d.control(s)
	switch what {
	case stall:
		// Hosts routinely probe for optional descriptors during enumeration.
		log.Debug().Uint8("request", s.request).Uint16("value", s.value).Msg("Stalled unsupported control request")
		d.dataIN = false
		write32(in0, epActive|epStall)
		receiveSetup()
		return
	case setAddress:
		// DWC2 applies this address after the IN status packet.
		write32(devConfig, read32(devConfig)&^addrMask|uint32(s.value)<<4)
		log.Debug().Uint16("address", s.value).Msg("Set USB address")
	case setEndpoint:
		d.configure()
		if s.kind == 0 && s.request == 9 { // SET_CONFIGURATION resets all interfaces
			d.serial = serialPort{
				coding:  [7]byte{0, 0xc2, 1, 0, 0, 0, 8}, // 115200 8N1
				restart: allSerial,
			}
			d.stopSerial()
		}
	case setSerial:
		d.stopSerial()
	case readCoding:
		d.codingOUT = true
		write32(out0+epSize, onePacket|64)
		write32(out0+epDMA, busAlias|rxAddr)
		write32(out0, enable|clearNAK|epActive)
		return
	}
	d.sendControl(data)
}

// EP0 DMA handles one USB packet at a time. The composite configuration
// spans two packets, but a host can also request only its nine-byte header.
func (d *controller) sendControl(data []byte) {
	n := min(len(data), 64)
	d.more = data[n:]
	send(in0, txAddr, data[:n])
}

func (d *controller) finishCoding() {
	d.codingOUT = false
	if read32(out0+epSize)&0x7f != 64-7 {
		write32(in0, epActive|epStall)
		receiveSetup()
		return
	}
	a, b := read32(rxAddr), read32(rxAddr+4)
	d.serial.coding = [7]byte{byte(a), byte(a >> 8), byte(a >> 16), byte(a >> 24), byte(b), byte(b >> 8), byte(b >> 16)}
	log.Debug().Uint32("baud", a).Msg("Set virtual serial line coding")
	send(in0, txAddr, nil)
}

func (d *controller) poll(now uint32) {
	status := read32(interrupts)
	if status&busReset != 0 {
		write32(interrupts, busReset)
		d.reset()
		return
	}
	if status&enumDone != 0 {
		write32(interrupts, enumDone)
		write32(devCtl, 1<<8|1<<10) // clear global IN and OUT NAK
		if read32(devStatus)&6 != 0 {
			d.speed = fullSpeed
		} else {
			d.speed = 0
		}
		log.Debug().Uint32("at_us", now).Bool("high_speed", d.speed == 0).Msg("USB speed negotiated")
	}
	if status&inEvent != 0 {
		ctrl, keys := read32(in0+epInt), read32(in1+epInt)
		write32(in0+epInt, ctrl)
		write32(in1+epInt, keys)
		if (ctrl|keys)&(1<<2) != 0 {
			log.Error().Uint32("ep0_status", ctrl).Uint32("ep1_status", keys).Msg("USB IN DMA error")
			fault(5)
		}
		if ctrl&(1<<3) != 0 {
			log.Warn().Uint32("at_us", now).Msg("Control IN timed out, rearming setup")
			d.dataIN = false
			receiveSetup()
		} else if ctrl&complete != 0 {
			if len(d.more) != 0 {
				d.sendControl(d.more)
			} else if d.dataIN {
				// IN data has been read. Receive the host's OUT status ZLP.
				d.dataIN = false
				write32(out0+epSize, onePacket)
				write32(out0+epDMA, busAlias|rxAddr)
				write32(out0, enable|clearNAK|epActive)
			} else {
				receiveSetup()
			}
		}
		if keys&(complete|1<<3) != 0 {
			d.busy = false
			if keys&(1<<3) != 0 {
				log.Warn().Uint32("at_us", now).Msg("HID transfer timed out, retrying latest report")
				d.pending = true
			} else {
				d.hidOK = true
				if d.sleep.flight {
					// Release only after the host acknowledged the press.
					d.sleep.queued, d.sleep.flight = false, false
					d.pending = true
				}
				log.Trace().Uint32("at_us", now).Msg("HID transfer complete")
			}
		}
	}
	if status&outEvent != 0 {
		event := read32(out0 + epInt)
		write32(out0+epInt, event)
		if event&(1<<2) != 0 {
			log.Error().Uint32("ep0_status", event).Msg("USB OUT DMA error")
			fault(5)
		}
		if event&setupDone != 0 {
			d.handleSetup()
		} else if event&complete != 0 {
			if d.codingOUT {
				d.finishCoding()
			} else {
				receiveSetup()
			}
		}
	}
	if !d.busy && d.due(now) {
		r := d.current
		d.sleep.flight = d.sleep.queued
		if d.sleep.flight {
			r[len(r)-1] |= sleepBit
		}
		send(in1, keysAddr, r[:])
		log.Trace().Uint32("at_us", now).Bool("pending", d.pending).Msg("Submitted HID report")
		d.busy, d.pending, d.lastSent = true, false, now
	}
	if status&(inEvent|outEvent) != 0 {
		d.serialEvents(status)
	}
	d.serviceSerial(now)
}
