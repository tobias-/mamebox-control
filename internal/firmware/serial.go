package firmware

// USB CDC ACM. The host can set line coding, but no physical UART is used.
// Interface 1 controls the port, interface 2 carries the log stream.
const (
	notifyEP = 1 << iota
	logEP
	commandEP
	allSerial = notifyEP | logEP | commandEP
)

var serialEPs = [...]uint32{in2, in3, out3}

type serialPort struct {
	dmaOffset, queuedBytes uint32

	terminal
	coding                 [7]byte
	dtr, notify, notifying bool
	rearmOUT               bool
	halted, restart, flush byte
	failed                 bool
	sendingReply, echoing  bool
	resumeIN               bool

	// Keep the queue head until the last byte is acknowledged. A bus reset
	// can then restart the interrupted record without losing later events.
	line                 [256]byte
	size, offset, flight int
}

func (d *controller) serialControl(req setup) ([]byte, action) {
	s := &d.serial
	if req.kind&0x80 == 0 && req.length != 0 {
		if req.kind == 0x21 && req.index == 1 && req.request == 0x20 && req.value == 0 && req.length == 7 {
			return nil, readCoding // SET_LINE_CODING has an OUT data stage
		}
		return nil, stall
	}
	var data []byte
	switch req.kind {
	case 0x21, 0xa1:
		if req.index != 1 {
			return nil, stall
		}
		switch {
		case req.kind == 0xa1 && req.request == 0x21 && req.value == 0:
			data = s.coding[:] // GET_LINE_CODING
		case req.kind == 0x21 && req.request == 0x22: // SET_CONTROL_LINE_STATE
			dtr := req.value&1 != 0
			if s.dtr != dtr {
				s.dtr, s.notify = dtr, true
				if !dtr {
					s.terminal = terminal{}
					s.queuedBytes = 0
					if s.sendingReply {
						s.echoing = false
						s.flight, s.offset, s.size, s.sendingReply = 0, 0, 0, false
						s.restart |= logEP
						return nil, setSerial
					}
				}
				log.Info().Bool("open", dtr).Msg("Serial port state changed")
			}
		case req.kind == 0x21 && req.request == 0x23: // SEND_BREAK, no UART
		default:
			return nil, stall
		}
	case 0x01, 0x81:
		if req.index != 1 && req.index != 2 || req.value != 0 {
			return nil, stall
		}
		switch {
		case req.kind == 0x81 && req.request == 0: // GET_STATUS
			data = d.response[:]
		case req.kind == 0x81 && req.request == 10: // GET_INTERFACE
			data = d.response[:1]
		case req.kind == 0x01 && req.request == 11: // SET_INTERFACE
			mask := byte(notifyEP)
			if req.index == 2 {
				mask = logEP | commandEP
			}
			s.halted &^= mask
			s.restart |= mask
			return nil, setSerial
		default:
			return nil, stall
		}
	case 0x02, 0x82:
		var mask byte
		switch req.index {
		case 0x82:
			mask = notifyEP
		case 0x83:
			mask = logEP
		case 0x03:
			mask = commandEP
		default:
			return nil, stall
		}
		switch {
		case req.kind == 0x82 && req.request == 0 && req.value == 0:
			data = d.response[:]
			if s.halted&mask != 0 {
				data[0] = 1
			}
		case req.kind == 0x02 && req.value == 0 && (req.request == 1 || req.request == 3):
			if req.request == 3 {
				s.halted |= mask
			} else {
				s.halted &^= mask
			}
			s.restart |= mask
			return nil, setSerial
		default:
			return nil, stall
		}
	default:
		return nil, stall
	}
	return data[:min(int(req.length), len(data))], reply
}

func (d *controller) bulkSize() uint32 {
	if d.speed == fullSpeed {
		return 64
	}
	return 512
}

func (d *controller) armCommands() {
	// Hold the DMA buffer until we have processed the whole packet.
	write32(out3+epSize, onePacket|d.bulkSize())
	write32(out3+epDMA, busAlias|(commandAddr+d.serial.dmaOffset))
	write32(out3, read32(out3)&^setNAK|enable|clearNAK)
}

// Serial reconfiguration may meet a transfer whose host has stopped reading.
// Request cancellation once, then observe completion on future poll passes.
func (d *controller) stopSerial() {
	s := &d.serial
	for i, ep := range serialEPs {
		mask := byte(1 << i)
		if s.restart&mask == 0 {
			continue
		}
		if ctl := read32(ep); ctl&enable != 0 {
			write32(ep, ctl|disable|setNAK)
			if ep != out3 {
				s.flush |= mask
			}
		}
	}
}

// Never spin on a FIFO flush or an endpoint. Only the affected serial
// endpoints are paused. No serial operation uses waitReg or flush.
func (d *controller) startSerial() {
	s := &d.serial
	for i, ep := range serialEPs {
		mask := byte(1 << i)
		if s.restart&mask == 0 || read32(ep)&enable != 0 || read32(resetCtl)&(1<<5) != 0 {
			continue
		}
		if s.flush&mask != 0 {
			fifo := uint32(i + 2)
			write32(resetCtl, 1<<5|fifo<<6)
			s.flush &^= mask
			return
		}
		write32(ep+epInt, ^uint32(0))
		s.restart &^= mask
		if d.configuration == 0 {
			write32(ep, 0)
			continue
		}
		ctl := uint32(data0 | epActive | setNAK)
		switch ep {
		case in2:
			ctl |= 2<<22 | 3<<18 | 16 // interrupt, FIFO 2
			s.notifying, s.notify = false, s.dtr
		case in3:
			ctl |= 3<<22 | 2<<18 | d.bulkSize() // bulk, FIFO 3
			if s.resumeIN {
				// Interrupting a log is not a host endpoint reset. Keep
				// the current USB data toggle for the ZMODEM reply.
				ctl &^= data0
				s.resumeIN = false
			}
			s.flight = 0
		case out3:
			s.rxSize, s.rxPos = 0, 0
			s.dmaOffset, s.queuedBytes = 0, 0
			ctl |= 2<<18 | d.bulkSize()
			s.rearmOUT = true
		}
		if s.halted&mask != 0 {
			ctl |= epStall
		}
		write32(ep, ctl)
	}
}

func (d *controller) serialEvents(status uint32) {
	s := &d.serial
	for i, ep := range serialEPs {
		if ep == out3 && status&outEvent == 0 || ep != out3 && status&inEvent == 0 {
			continue
		}
		event := read32(ep + epInt)
		if event == 0 {
			continue
		}
		write32(ep+epInt, event)
		if (s.restart|s.halted)&(1<<i) != 0 || d.configuration == 0 || s.failed {
			continue
		}
		if event&(1<<2) != 0 { // Isolate CDC DMA failures from the keyboard.
			s.failed = true
			log.Error().Uint32("endpoint", ep).Msg("Serial DMA error, disabling logs until reconfiguration")
			continue
		}
		if event&(complete|1<<3) == 0 {
			continue
		}
		switch ep {
		case in2:
			s.notifying = false
			if event&complete == 0 {
				s.notify = true
			}
		case in3:
			if s.flight > 0 && event&complete != 0 {
				s.offset += s.flight
				if s.offset == s.size {
					if !s.sendingReply {
						d.logs.pop()
					}
					s.sendingReply, s.echoing = false, false
					s.size, s.offset = 0, 0
				}
			}
			s.flight = 0
		case out3:
			if s.dtr && event&complete != 0 {
				remaining := read32(out3+epSize) & 0x7ffff
				if remaining <= d.bulkSize() {
					if s.rxPos < s.rxSize {
						s.queuedBytes = d.bulkSize() - remaining
					} else {
						s.rxOffset = s.dmaOffset
						s.rxSize, s.rxPos = d.bulkSize()-remaining, 0
					}
				}
			}
			s.rearmOUT = true
		}
	}
}

// A new HID report gets the first requested poll interval (bInterval=1).
// Keep yielding if another state is queued behind it. If the host doesn't
// poll an idle keyboard, a lone outstanding report mustn't silence the TTY.
func (d *controller) prioritizeHID(now uint32) bool {
	if !d.busy {
		return false
	}
	interval := uint32(125)
	if d.speed == fullSpeed {
		interval = 1000
	}
	return d.pending || now-d.lastSent < interval
}

func (d *controller) serviceSerial(now uint32) {
	s := &d.serial
	if s.restart != 0 {
		d.startSerial()
	}
	// Completions and setup still progress. Only new CDC traffic waits.
	if d.configuration == 0 || s.failed || (s.z == nil && d.prioritizeHID(now)) {
		return
	}
	blocked := s.restart | s.halted
	if blocked&commandEP == 0 && (s.rearmOUT || s.rxPos < s.rxSize) {
		if s.rxPos == s.rxSize && s.queuedBytes != 0 {
			s.rxOffset = s.dmaOffset
			s.rxSize, s.rxPos, s.queuedBytes = s.queuedBytes, 0, 0
		}
		// Arm the other slot before parsing. Each DMA completes on one
		// packet even if a sender pauses at a full packet for an ACK.
		if s.rearmOUT && s.z != nil && s.queuedBytes == 0 && s.rxPos < s.rxSize {
			s.dmaOffset = s.rxOffset ^ 512
			d.armCommands()
			s.rearmOUT = false
		}
		// During uploads drain the current DMA packet in one poll. A
		// pending ZMODEM event or reply leaves the cursor parked until
		// the foreground handler or the IN endpoint can make progress.
		for s.rxPos < s.rxSize {
			before := s.rxPos
			s.receiveWord(now)
			if s.z == nil || s.rxPos == before {
				break
			}
		}
		if s.rearmOUT && s.rxPos == s.rxSize && s.queuedBytes == 0 {
			s.dmaOffset = 0
			d.armCommands()
			s.rearmOUT = false
		}
	}
	// Stop even an already formatted or partially sent log on the same
	// pass that recognizes an upload. Leave the record in the queue to
	// restart from byte zero afterwards. Never overwrite live DMA memory.
	quiet := s.cmd == cmdUpload || s.z != nil || s.draining
	if quiet {
		s.echoN = 0
	}
	if quiet && (!s.sendingReply || s.echoing) && s.size != 0 {
		s.sendingReply, s.echoing = false, false
		s.size, s.offset = 0, 0
		if s.flight != 0 {
			s.flight = 0
			s.restart |= logEP
			s.resumeIN = true
			d.stopSerial()
			return
		}
	}
	if s.notify && !s.notifying && blocked&notifyEP == 0 {
		state := [10]byte{0xa1, 0x20, 0, 0, 1, 0, 2, 0, 0, 0} // SERIAL_STATE
		if s.dtr {
			state[8] = 3 // DCD and DSR
		}
		send(in2, notifyAddr, state[:])
		s.notify, s.notifying = false, true
		return
	}
	if !s.dtr || s.flight != 0 || blocked&logEP != 0 {
		return
	}
	// Finish parsing the current OUT packet before starting more log data.
	if !s.sendingReply && s.rxPos < s.rxSize && s.z == nil && !s.draining {
		return
	}
	if s.size == 0 && s.echoN > 0 {
		s.size = copy(s.line[:], s.echo[:s.echoN])
		s.sendingReply, s.echoing, s.echoN = true, true, 0
	}
	if s.size == 0 && s.z != nil && s.z.Reply != "" {
		s.reply, s.z.Reply = s.z.Reply, ""
	}
	if s.size == 0 && s.reply != "" {
		s.size = copy(s.line[:], s.reply)
		s.sendingReply, s.reply = true, s.reply[s.size:]
	}
	if s.size == 0 && s.watch.active {
		s.size = s.watch.next(&s.line)
		if s.size == 0 {
			return // Keep the log stream out of the monitor.
		}
		s.sendingReply = true
	}
	if s.size == 0 {
		if quiet || s.interactive || s.cmd != 0 || d.logs == nil || d.logs.count == 0 {
			return
		}
		s.size = d.logs.queue[d.logs.head].encode(&s.line)
		if s.size == 0 {
			d.logs.dropped++
			d.logs.pop()
		}
		// Rescan switches between formatting and handing a packet to DMA.
		return
	}
	// Always send a short packet, even at full speed. Bound the work to
	// 16 uncached word writes per scan, with no trailing ZLP needed.
	s.flight = min(s.size-s.offset, 63)
	send(in3, logAddr, s.line[s.offset:s.offset+s.flight])
}
