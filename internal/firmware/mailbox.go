//go:build tamago

package firmware

// Below RamStart the MMU maps the Pi's RAM as uncached device memory.
// Use the matching VideoCore L2 alias for the original BCM2835.
const (
	message = 0x20000
	// Keep USB power separate from command line and SD transactions so a
	// delayed response cannot be mistaken for USB power confirmation.
	usbMessage = 0x34000
	mbox       = 0x2000b880
)

// Single property tag on mailbox channel 8. Payload starts at word five.
func property(message, tag, size uint32) (uint32, bool) {
	write32(message, 24+size)
	write32(message+4, 0)
	write32(message+8, tag)
	write32(message+12, size)
	write32(message+16, 0)
	write32(message+20+size, 0)
	token := busAlias | message | 8
	start := micros()
	for read32(mbox+0x38)&(1<<31) != 0 {
		if micros()-start > 1000000 {
			log.Error().Uint32("tag", tag).Msg("Mailbox write timed out")
			return 0, false
		}
	}
	write32(mbox+0x20, token)
	for {
		if micros()-start > 1000000 {
			log.Error().Uint32("tag", tag).Msg("Mailbox response timed out")
			return 0, false
		}
		if read32(mbox+0x18)&(1<<30) == 0 && read32(mbox)&0x3fffffff == message|8 {
			break
		}
	}
	response := read32(message + 16)
	length := response & 0x7fffffff
	status := read32(message + 4)
	ok := status == 0x80000000 && response>>31 == 1 && length <= size
	if !ok {
		log.Error().Uint32("tag", tag).Uint32("status", status).Uint32("response", response).
			Msg("Invalid mailbox response")
	}
	return length, ok
}

func usbPower() bool {
	write32(usbMessage+20, 3) // USB
	write32(usbMessage+24, 3) // on, wait for power
	n, ok := property(usbMessage, 0x28001, 8)
	return ok && n == 8 && read32(usbMessage+20) == 3 && read32(usbMessage+24)&3 == 1
}

func commandLine() string {
	const size = 2048
	n, ok := property(message, 0x50001, size)
	if !ok {
		return ""
	}
	var buf [size]byte
	for i := uint32(0); i < n; i += 4 {
		word := read32(message + 20 + i)
		for j := uint32(0); j < 4; j++ {
			if byte(word) == 0 {
				return string(buf[:i+j])
			}
			buf[i+j] = byte(word)
			word >>= 8
		}
	}
	return string(buf[:n])
}
