package firmware

// No report ID. One modifier byte, then one independent bit per usage
// 0x00..0x77. Reserved usages 0..3 are always clear. No six-key array.
var hidReport = [...]byte{
	0x05, 0x01, 0x09, 0x06, 0xa1, 0x01, // Desktop / Keyboard / Application
	0x05, 0x07, 0x15, 0x00, 0x25, 0x01, // Keyboard, logical range 0..1
	0x75, 0x01, 0x95, 0x08, 0x19, 0xe0, 0x29, 0xe7, 0x81, 0x02,
	0x95, 0x78, 0x19, 0x00, 0x29, 0x77, 0x81, 0x02,
	0xc0,
}

// Private testing only, pid.codes test VID/PID 1209:0001.
var deviceDesc = []byte{
	18, 1, 0, 2, 0, 0, 0, 64, 0x09, 0x12, 0x01, 0, 0, 1, 0, 1, 0, 1,
}
var qualifier = []byte{10, 6, 0, 2, 0, 0, 0, 64, 1, 0}
var languages = []byte{4, 3, 9, 4}
var product = []byte{16, 3, 'M', 0, 'A', 0, 'M', 0, 'E', 0, 'b', 0, 'o', 0, 'x', 0}

func configDesc(kind byte) []byte {
	return []byte{
		9, kind, 34, 0, 1, 1, 0, 0x80, 250, // bus powered, up to 500 mA
		9, 4, 0, 0, 1, 3, 0, 0, 0, // report-only HID, no boot protocol
		9, 0x21, 0x11, 0x01, 0, 1, 0x22, byte(len(hidReport)), 0,
		7, 5, 0x81, 3, byte(len(report{})), 0, 1, // interrupt IN every (micro)frame
	}
}

var config = configDesc(2)
var otherSpeed = configDesc(7)

type setup struct {
	kind, request        byte
	value, index, length uint16
}

type keyboard struct {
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
)

// All descriptors and responses fit in one EP0 packet. A nil reply with
// action reply is a successful zero-length status packet.
func (k *keyboard) control(s setup) ([]byte, action) {
	if s.kind&0x80 == 0 && s.length != 0 {
		return nil, stall
	}
	if s.kind&0x1f == 1 && s.index != 0 {
		return nil, stall
	}
	var data []byte
	switch uint16(s.kind)<<8 | uint16(s.request) {
	case 0x8006: // GET_DESCRIPTOR, device
		switch s.value {
		case 0x0100:
			data = deviceDesc
		case 0x0200:
			data = config
		case 0x0300:
			data = languages
		case 0x0301:
			data = product
		case 0x0600:
			data = qualifier
		case 0x0700:
			data = otherSpeed
		default:
			return nil, stall
		}
	case 0x8106: // GET_DESCRIPTOR, interface
		switch s.value {
		case 0x2100:
			data = config[18:27]
		case 0x2200:
			data = hidReport[:]
		default:
			return nil, stall
		}
	case 0x8000, 0x8100:
		data = []byte{0, 0} // GET_STATUS
	case 0x8200:
		data = []byte{0, 0}
		if s.index == 0x81 && k.halted {
			data[0] = 1
		}
	case 0x0005: // SET_ADDRESS
		if s.value > 127 {
			return nil, stall
		}
		return nil, setAddress
	case 0x8008:
		data = []byte{k.configuration}
	case 0x0009: // SET_CONFIGURATION
		if s.value > 1 {
			return nil, stall
		}
		k.configuration = byte(s.value)
		k.halted, k.pending = false, true
		log.Info().Uint8("configuration", k.configuration).Msg("Host selected USB configuration")
		return nil, setEndpoint
	case 0x810a:
		data = []byte{0} // GET_INTERFACE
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
		data = []byte{k.idle}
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
