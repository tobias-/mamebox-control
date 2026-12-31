// Package zmodem implements a bounded, single-file ZMODEM receiver.
// The caller supplies one byte at a time and drains each event before
// feeding more input. No file names or commands from the wire are used.
package zmodem

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"hash/crc32"
	"strconv"
)

const (
	zrqinit = 0
	zrinit  = 1
	zsinit  = 2
	zack    = 3
	zfile   = 4
	zfin    = 8
	zrpos   = 9
	zdata   = 10
	zeof    = 11
	zdle    = 0x18
	crce    = 'h' // end frame
	crcg    = 'i' // stream
	crcq    = 'j' // stream, ACK
	crcw    = 'k' // end frame, ACK
)

const (
	pad = iota
	stars
	kind
	header
	body
	trailer
	finish
)

// Event identifies work that must be completed outside the USB poller.
type Event byte

// Receiver events in transfer order. Failed can occur at any point.
const (
	// Receiving means the parser can consume more bytes.
	Receiving Event = iota
	Open
	Write
	Close
	Done
	Failed
)

// Receiver accepts hexadecimal, binary CRC16 and binary CRC32 frames.
type Receiver struct {
	Event                        Event
	Reply                        string
	Size, position               uint32
	maxSize                      uint32
	phase, n, cancels            int
	frame, end                   byte
	escaped, wide, ascii, closed bool
	hdr                          [14]byte
	block                        [8192]byte
	crc                          uint32
	count                        int
}

// New advertises full duplex, overlapping I/O and CRC32. A sender can
// also start the exchange by sending ZRQINIT without a prior prompt.
func New(limit uint32, prompt bool) *Receiver {
	r := &Receiver{maxSize: limit}
	if prompt {
		r.invite()
	}
	return r
}

func (r *Receiver) invite() { r.respond(zrinit, 0x23000000) }

// Data is valid until the caller acknowledges the Write event.
func (r *Receiver) Data() []byte { return r.block[:r.n] }

func crc16(crc uint16, b byte) uint16 {
	crc ^= uint16(b) << 8
	for range 8 {
		if crc&0x8000 != 0 {
			crc = crc<<1 ^ 0x1021
		} else {
			crc <<= 1
		}
	}
	return crc
}

func (r *Receiver) respond(frame byte, arg uint32) {
	var h [7]byte
	h[0] = frame
	binary.LittleEndian.PutUint32(h[1:], arg)
	var crc uint16
	for _, c := range h[:5] {
		crc = crc16(crc, c)
	}
	binary.BigEndian.PutUint16(h[5:], crc)
	r.Reply = "**\x18B" + hex.EncodeToString(h[:]) + "\r\x8a"
	if frame != zfin && frame != zack {
		r.Reply += "\x11"
	}
}

// Accept resumes reception after successful storage I/O.
func (r *Receiver) Accept() {
	switch r.Event {
	case Open:
		r.respond(zrpos, 0)
	case Write:
		r.position += uint32(r.n)
		if r.end == crcw || r.end == crcq {
			r.respond(zack, r.position)
		}
		if r.end == crcg || r.end == crcq {
			r.phase = body
		}
	case Close:
		r.closed = true
		r.invite()
	}
	r.Event = Receiving
	r.n = 0
}

func (r *Receiver) checksum(c byte) {
	if r.wide {
		r.crc = crc32.IEEETable[byte(r.crc)^c] ^ r.crc>>8
	} else {
		r.crc = uint32(crc16(uint16(r.crc), c))
	}
}

func (r *Receiver) checkHeader() {
	if r.ascii {
		if _, err := hex.Decode(r.hdr[:7], r.hdr[:]); err != nil {
			r.Event = Failed
			return
		}
	}
	h := r.hdr[:]
	if r.wide {
		if crc32.ChecksumIEEE(h[:5]) != binary.LittleEndian.Uint32(h[5:]) {
			r.Event = Failed
			return
		}
	} else {
		var crc uint16
		for _, c := range h[:7] {
			crc = crc16(crc, c)
		}
		if crc != 0 {
			r.Event = Failed
			return
		}
	}
	r.phase, r.n = pad, 0
	r.frame = h[0]
	pos := binary.LittleEndian.Uint32(h[1:])
	switch {
	case r.frame == zrqinit && r.Size == 0:
		r.invite()
	case (r.frame == zfile || r.frame == zsinit) && r.Size == 0 && !r.ascii:
		r.phase = body
	case r.frame == zdata && r.Size != 0 && !r.closed && pos == r.position && !r.ascii:
		r.phase = body
	case r.frame == zeof && r.Size != 0 && pos == r.position && pos == r.Size && !r.closed:
		r.Event = Close
	case r.frame == zfin && r.closed:
		r.respond(zfin, 0)
		r.phase = finish
	default:
		r.Event = Failed
	}
}

func (r *Receiver) resetCRC() {
	r.crc = 0
	if r.wide {
		r.crc = ^uint32(0)
	}
}

func (r *Receiver) packet() {
	if r.n == 0 {
		r.resetCRC()
	}
	r.checksum(r.end)
	r.phase, r.count = trailer, 0
}

func (r *Receiver) checkPacket() {
	r.phase = pad
	switch r.frame {
	case zfile:
		_, meta, ok := bytes.Cut(r.Data(), []byte{0})
		if !ok {
			r.Event = Failed
			return
		}
		if end := bytes.IndexAny(meta, " \x00"); end >= 0 {
			meta = meta[:end]
		}
		size, err := strconv.ParseUint(string(meta), 10, 32)
		if err != nil || size == 0 || size > uint64(r.maxSize) {
			r.Event = Failed
			return
		}
		r.Size = uint32(size)
		r.Event = Open
	case zsinit:
		r.respond(zack, 1)
		r.n = 0
	case zdata:
		if uint32(r.n) > r.Size-r.position {
			r.Event = Failed
			return
		}
		r.Event = Write
	}
}

// Feed stops at an event or reply. The transport applies backpressure
// until the caller has handled it, including in the middle of a DMA word.
func (r *Receiver) Feed(c byte) {
	if c == zdle {
		r.cancels++
		if r.cancels >= 5 {
			r.Event = Failed
			return
		}
	} else {
		r.cancels = 0
	}
	switch r.phase {
	case pad:
		if c == 3 && r.Size == 0 {
			r.Event = Failed
			return
		}
		if c == '*' {
			r.phase = stars
		}
		return
	case stars:
		if c == zdle {
			r.phase = kind
		} else if c != '*' {
			r.phase = pad
		}
		return
	case kind:
		if c != 'A' && c != 'B' && c != 'C' {
			r.Event = Failed
			return
		}
		r.ascii, r.wide = c == 'B', c == 'C'
		r.phase, r.n = header, 0
		return
	case finish:
		if c == 'O' {
			r.n++
			if r.n == 2 {
				r.Event = Done
			}
		} else if c != '\r' && c != '\n' && c != 0x8a && c != 0x11 {
			r.Event = Failed
		}
		return
	}
	// Unquoted software flow-control bytes can occur between wire bytes.
	if c&0x7f == 0x11 || c&0x7f == 0x13 {
		return
	}
	if r.escaped {
		r.escaped = false
		switch {
		case r.phase == body && c >= crce && c <= crcw:
			r.end = c
			r.packet()
			return
		case c == 'l':
			c = 127
		case c == 'm':
			c = 255
		case c&0x60 == 0x40:
			c ^= 0x40
		default:
			r.Event = Failed
			return
		}
	} else if c == zdle {
		r.escaped = true
		return
	}
	switch r.phase {
	case header:
		r.hdr[r.n] = c
		r.n++
		if r.ascii && r.n == 14 || r.wide && r.n == 9 || !r.ascii && !r.wide && r.n == 7 {
			r.checkHeader()
		}
	case body:
		if r.n == len(r.block) {
			r.Event = Failed
			return
		}
		if r.n == 0 {
			r.resetCRC()
		}
		r.checksum(c)
		r.block[r.n] = c
		r.n++
	case trailer:
		if r.wide {
			if byte(^r.crc>>uint(8*r.count)) != c {
				r.Event = Failed
				return
			}
		} else if byte(r.crc>>uint(8-8*r.count)) != c {
			r.Event = Failed
			return
		}
		r.count++
		if r.wide && r.count == 4 || !r.wide && r.count == 2 {
			r.checkPacket()
		}
	}
}
