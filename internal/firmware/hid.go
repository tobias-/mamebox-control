package firmware

// No report ID. One modifier byte, then one independent bit per usage
// 0x00..0x76. The final bit is Generic Desktop / System Sleep.
var hidReport = [...]byte{
	0x05, 0x01, 0x09, 0x06, 0xa1, 0x01, // Desktop / Keyboard / Application
	0x05, 0x07, 0x15, 0x00, 0x25, 0x01, // Keyboard, logical range 0..1
	0x75, 0x01, 0x95, 0x08, 0x19, 0xe0, 0x29, 0xe7, 0x81, 0x02,
	0x95, 0x77, 0x19, 0x00, 0x29, 0x76, 0x81, 0x02,
	0xc0,
	0x05, 0x01, 0x09, 0x80, 0xa1, 0x01, // Desktop / System Control
	0x09, 0x82, 0x95, 0x01, 0x81, 0x02, // System Sleep, one variable bit
	0xc0,
}

// Composite device with an interface association for the two CDC interfaces.
// Private testing only, pid.codes test VID/PID 1209:0001.
var deviceDesc = []byte{
	18, 1, 0, 2, 0xef, 2, 1, 64, 0x09, 0x12, 0x01, 0, 1, 1, 0, 1, 0, 1,
}
var qualifier = []byte{10, 6, 0, 2, 0xef, 2, 1, 64, 1, 0}
var languages = []byte{4, 3, 9, 4}
var product = []byte{16, 3, 'M', 0, 'A', 0, 'M', 0, 'E', 0, 'b', 0, 'o', 0, 'x', 0}

func configDesc(kind byte, packet uint16) []byte {
	return []byte{
		9, kind, 100, 0, 3, 1, 0, 0x80, 250, // bus powered, up to 500 mA
		9, 4, 0, 0, 1, 3, 0, 0, 0, // report-only HID, no boot protocol
		9, 0x21, 0x11, 0x01, 0, 1, 0x22, byte(len(hidReport)), 0,
		7, 5, 0x81, 3, byte(len(report{})), 0, 1, // interrupt IN every (micro)frame

		8, 11, 1, 2, 2, 2, 0, 0, // IAD groups interfaces 1 and 2
		9, 4, 1, 0, 1, 2, 2, 0, 0, // CDC ACM control
		5, 0x24, 0, 0x20, 1, // CDC 1.20 header
		5, 0x24, 1, 0, 2, // call management
		4, 0x24, 2, 6, // line coding, serial state, break
		5, 0x24, 6, 1, 2, // union
		7, 5, 0x82, 3, 16, 0, 8, // interrupt IN notifications
		9, 4, 2, 0, 2, 0x0a, 0, 0, 0, // CDC data
		7, 5, 0x03, 2, byte(packet), byte(packet >> 8), 0,
		7, 5, 0x83, 2, byte(packet), byte(packet >> 8), 0,
	}
}

// Construct descriptors once, outside the poll loop. Index by negotiated speed.
var config = [2][]byte{configDesc(2, 512), configDesc(2, 64)}
var otherSpeed = [2][]byte{configDesc(7, 64), configDesc(7, 512)}

type setup struct {
	kind, request        byte
	value, index, length uint16
}

const sleepBit = 0x80

type startHold struct {
	since          uint32
	timing, fired  bool
	queued, flight bool
}

func (h *startHold) sample(w *wiring, pressed, now uint32) bool {
	a, b := w.pins[7], w.pins[15]
	if a == 0 || b == 0 || w.probe {
		h.timing = false
		return false
	}
	starts := uint32(1)<<a | uint32(1)<<b
	if pressed&starts != starts {
		h.timing = false
		if pressed&starts == 0 {
			h.fired = false
		}
		return false
	}
	if h.fired {
		return false
	}
	if !h.timing {
		h.since, h.timing = now, true
		return false
	}
	if now-h.since < 5_000_000 {
		return false
	}
	h.fired = true
	return true
}

type keyboard struct {
	sleep               startHold
	current             report
	configuration, idle byte
	halted, pending     bool
	lastSent            uint32
}

func (k *keyboard) update(r report) {
	if k.current != r {
		k.current = r
		k.pending = true
	}
}

func (k *keyboard) due(now uint32) bool {
	return k.configuration == 1 && !k.halted && (k.pending ||
		k.idle != 0 && now-k.lastSent >= uint32(k.idle)*4000)
}

type action byte

const (
	stall action = iota
	reply
	setAddress
	setEndpoint
	setSerial
	readCoding
)

// A nil reply with action reply is a successful zero-length status packet.
func (d *controller) control(s setup) ([]byte, action) {
	k := &d.keyboard
	d.response = [2]byte{}
	switch s.kind & 0x1f {
	case 1: // interface
		if s.index != 0 {
			return d.serialControl(s)
		}
	case 2: // endpoint
		if s.index != 0 && s.index != 0x80 && s.index != 0x81 {
			return d.serialControl(s)
		}
	}
	if s.kind&0x80 == 0 && s.length != 0 {
		return nil, stall
	}
	var data []byte
	switch uint16(s.kind)<<8 | uint16(s.request) {
	case 0x8006: // GET_DESCRIPTOR, device
		switch s.value {
		case 0x0100:
			data = deviceDesc
		case 0x0200:
			data = config[d.speed]
		case 0x0300:
			data = languages
		case 0x0301:
			data = product
		case 0x0600:
			data = qualifier
		case 0x0700:
			data = otherSpeed[d.speed]
		default:
			return nil, stall
		}
	case 0x8106: // GET_DESCRIPTOR, interface
		switch s.value {
		case 0x2100:
			data = config[d.speed][18:27]
		case 0x2200:
			data = hidReport[:]
		default:
			return nil, stall
		}
	case 0x8000, 0x8100:
		data = d.response[:] // GET_STATUS
	case 0x8200:
		data = d.response[:]
		if s.index == 0x81 && k.halted {
			data[0] = 1
		}
	case 0x0005: // SET_ADDRESS
		if s.value > 127 {
			return nil, stall
		}
		return nil, setAddress
	case 0x8008:
		d.response[0] = k.configuration
		data = d.response[:1]
	case 0x0009: // SET_CONFIGURATION
		if s.value > 1 {
			return nil, stall
		}
		k.configuration = byte(s.value)
		if k.configuration == 0 {
			k.sleep = startHold{}
		}
		k.halted, k.pending = false, true
		log.Info().Uint8("configuration", k.configuration).Msg("Host selected USB configuration")
		return nil, setEndpoint
	case 0x810a:
		data = d.response[:1] // GET_INTERFACE
	case 0x010b: // SET_INTERFACE
		if s.value != 0 {
			return nil, stall
		}
		k.halted, k.pending = false, true
		return nil, setEndpoint
	case 0x0201, 0x0203: // CLEAR/SET_FEATURE (endpoint halt)
		if s.index != 0x81 || s.value != 0 {
			return nil, stall
		}
		k.halted, k.pending = s.request == 3, true
		log.Debug().Bool("halted", k.halted).Msg("Host changed endpoint halt")
		return nil, setEndpoint
	case 0xa101: // GET_REPORT
		if s.value != 0x0100 {
			return nil, stall
		}
		data = k.current[:]
	case 0xa102: // GET_IDLE
		d.response[0] = k.idle
		data = d.response[:1]
	case 0x210a: // SET_IDLE, in units of 4 ms
		if byte(s.value) != 0 {
			return nil, stall
		}
		k.idle = byte(s.value >> 8)
		log.Debug().Int("idle_ms", int(k.idle)*4).Msg("Set HID idle interval")
	default:
		return nil, stall
	}
	return data[:min(int(s.length), len(data))], reply
}
