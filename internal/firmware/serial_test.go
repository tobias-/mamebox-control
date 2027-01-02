package firmware

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"strings"
	"testing"

	"github.com/tobias-/mamebox-control/internal/firmwareimage"
	"github.com/tobias-/mamebox-control/internal/zmodem"
)

func serialFixture(t *testing.T, status uint32) *controller {
	t.Helper()
	registers = map[uint32]uint32{resetCtl: 1 << 31, devStatus: status}
	d := &controller{logs: &serialLogger{}}
	d.logs.configure("mamebox=probe log_level=debug")
	if !d.init() {
		t.Fatal("DWC2 initialization")
	}
	registers[interrupts] = busReset | enumDone
	d.poll(micros())
	d.poll(micros())
	if d.request(t, setup{0, 9, 1, 0, 0}) == nil {
		t.Fatal("device not configured")
	}
	d.event(in1, complete)
	return d
}

func (d *controller) setDTR(t *testing.T, value uint16) {
	t.Helper()
	if d.request(t, setup{0x21, 0x22, value, 1, 0}) == nil || d.serial.dtr != (value&1 == 1) {
		t.Fatal("SET_CONTROL_LINE_STATE")
	}
}

func TestCompositeDescriptors(t *testing.T) {
	for _, tt := range []struct {
		speed         uint32
		packet, other uint16
	}{{0, 512, 64}, {2, 64, 512}, {6, 64, 512}} {
		d := serialFixture(t, tt.speed)
		dev := d.request(t, setup{0x80, 6, 0x0100, 0, 18})
		if !bytes.Equal(dev[4:8], []byte{0xef, 2, 1, 64}) {
			t.Fatal("missing IAD device class")
		}
		for _, kind := range []uint16{2, 7} {
			b := d.request(t, setup{0x80, 6, kind << 8, 0, 255})
			if len(b) != 100 || binary.LittleEndian.Uint16(b[2:]) != 100 || b[4] != 3 || b[1] != byte(kind) {
				t.Fatalf("configuration header %x", b)
			}
			for _, length := range []uint16{9, 63, 64, 65, 100} {
				if got := d.request(t, setup{0x80, 6, kind << 8, 0, length}); !bytes.Equal(got, b[:length]) {
					t.Fatalf("descriptor truncated at %d: %x", length, got)
				}
			}
			if !bytes.Equal(b[34:42], []byte{8, 11, 1, 2, 2, 2, 0, 0}) ||
				!bytes.Equal(b[65:70], []byte{5, 0x24, 6, 1, 2}) ||
				b[72] != 0x82 || b[73] != 3 || b[79] != 2 || b[82] != 10 {
				t.Fatalf("CDC interfaces %x", b[34:])
			}
			want := tt.packet
			if kind == 7 {
				want = tt.other
			}
			for i, addr := range []byte{3, 0x83} {
				off := 86 + i*7
				if b[off+2] != addr || b[off+3] != 2 ||
					binary.LittleEndian.Uint16(b[off+4:]) != want {
					t.Fatalf("bulk endpoint %x", b[off:off+7])
				}
			}
		}
		if read32(in3)&0x7ff != uint32(tt.packet) || read32(out3)&0x7ff != uint32(tt.packet) ||
			read32(out3+epSize) != onePacket|uint32(tt.packet) || read32(out3+epDMA) != busAlias|commandAddr {
			t.Fatal("bulk endpoint size does not match negotiated speed")
		}
	}
}

func TestCDCControl(t *testing.T) {
	d := serialFixture(t, 0)
	get := setup{0xa1, 0x21, 0, 1, 7}
	if got := d.request(t, get); !bytes.Equal(got, []byte{0, 0xc2, 1, 0, 0, 0, 8}) {
		t.Fatalf("default line coding %x", got)
	}
	set := setup{0x21, 0x20, 0, 1, 7}
	d.setupPacket(t, set)
	if read32(out0)&enable == 0 || read32(out0+epSize) != onePacket|64 || read32(in0)&enable != 0 {
		t.Fatal("missing OUT data stage")
	}
	registers[rxAddr], registers[rxAddr+4] = 9600, 0x00070202
	registers[out0+epSize] = 64 - 7
	d.event(out0, complete)
	if read32(in0)&enable == 0 || read32(in0+epSize) != onePacket {
		t.Fatal("missing IN status packet")
	}
	d.event(in0, complete)
	want := []byte{0x80, 0x25, 0, 0, 2, 2, 7}
	if got := d.request(t, get); !bytes.Equal(got, want) {
		t.Fatalf("line coding %x", got)
	}
	d.setupPacket(t, set)
	registers[out0+epSize] = 64 - 6
	d.event(out0, complete)
	if read32(in0)&epStall == 0 || !bytes.Equal(d.request(t, get), want) {
		t.Fatal("malformed line coding changed the port")
	}
	for _, req := range []setup{{0x21, 0x20, 0, 1, 8}, {0x21, 0x22, 1, 0, 0}, {0x21, 0x22, 1, 2, 0}, {0x81, 6, 0x2200, 1, 255}, {0xa1, 0x21, 0, 0, 7}} {
		if d.request(t, req) != nil {
			t.Fatalf("accepted invalid request %+v", req)
		}
	}
	d.setDTR(t, 3)
	if read32(in2+epDMA) != busAlias|notifyAddr || !bytes.Equal(dmaBytes(notifyAddr, 10), []byte{0xa1, 0x20, 0, 0, 1, 0, 2, 0, 3, 0}) {
		t.Fatal("missing SERIAL_STATE")
	}
	d.event(in2, complete)
	d.event(out3, complete)
	if read32(out3)&enable == 0 || d.busy || d.pending {
		t.Fatal("serial input affected HID or failed to rearm")
	}
}

func (d *controller) drainLogs(t *testing.T) []byte {
	t.Helper()
	var data []byte
	for n := 0; d.logs.count > 0; n++ {
		if d.serial.flight == 0 {
			d.poll(micros()) // first packet follows the formatting pass
		}
		size := int(read32(in3+epSize) & 0x7ffff)
		if size == 0 || size != d.serial.flight || size > 63 || n > 1024 || read32(in3+epDMA) != busAlias|logAddr || read32(in3)&enable == 0 {
			t.Fatalf("invalid serial transfer %d, size %d", n, size)
		}
		data = append(data, dmaBytes(logAddr, size)...)
		d.event(in3, complete)
	}
	return data
}

func TestSerialBackpressure(t *testing.T) {
	d := serialFixture(t, 2)
	q := d.logs
	q.Info().Msg("boot")
	for i := 1; i < len(q.queue); i++ {
		q.Debug().Int("sequence", i).Msg("queued before opening")
	}
	d.poll(micros())
	if read32(in3)&enable != 0 || q.count != len(q.queue) {
		t.Fatal("logs sent before DTR")
	}
	d.setDTR(t, 1)
	d.poll(micros())
	saved := dmaBytes(logAddr, 64)
	if d.serial.flight == 0 {
		t.Fatal("no serial transfer")
	}
	// Leave notification and bulk IN unacknowledged throughout. HID must
	// continue to deliver every state even while the log queue overflows.
	for i := range 4096 {
		q.Info().Int("sequence", i).Msg("dropped")
		r := report{byte(i), byte(i >> 8), 0x40, 0xff}
		d.update(r)
		d.poll(micros())
		if !d.busy || !bytes.Equal(dmaBytes(keysAddr, 16), r[:]) {
			t.Fatalf("blocked keyboard at %d", i)
		}
		d.event(in1, complete)
	}
	if q.dropped != 4096 || q.count != len(q.queue) || !bytes.Equal(saved, dmaBytes(logAddr, 64)) {
		t.Fatal("overwrote the queue or in-flight packet")
	}
	d.event(in3, 1<<3) // retry without losing the head
	if !bytes.Equal(saved, dmaBytes(logAddr, 64)) {
		t.Fatal("retry changed packet")
	}
	data := d.drainLogs(t)
	lines := bytes.Split(bytes.TrimSpace(data), []byte("\n"))
	if len(lines) != len(q.queue)+1 || q.count != 0 || !bytes.Contains(lines[0], []byte("boot")) ||
		!bytes.Contains(lines[len(lines)-1], []byte(`"dropped":4096`)) {
		t.Fatalf("lost records or missing overflow notice, %d lines", len(lines))
	}
	for _, line := range lines {
		if !json.Valid(line) {
			t.Fatalf("broken log line %q", line)
		}
	}
}

func TestSerialCloseResetAndHalt(t *testing.T) {
	d := serialFixture(t, 0)
	d.logs.Info().Msg(strings.Repeat("x", 130))
	d.setDTR(t, 1)
	d.poll(micros())
	d.setDTR(t, 0)
	d.event(in3, complete)
	if d.serial.flight != 0 || d.logs.count != 1 {
		t.Fatal("submitted another chunk after close")
	}
	d.setDTR(t, 1)
	if d.serial.flight == 0 {
		t.Fatal("did not resume")
	}
	d.request(t, setup{2, 3, 0, 0x83, 0})
	if b := d.request(t, setup{0x82, 0, 0, 0x83, 2}); !bytes.Equal(b, []byte{1, 0}) || d.halted {
		t.Fatal("halt not isolated to serial endpoint")
	}
	d.request(t, setup{2, 1, 0, 0x83, 0})
	if d.serial.flight == 0 {
		t.Fatal("failed to resume cleared endpoint")
	}
	d.update(report{1, 2, 3})
	registers[interrupts] = busReset
	d.poll(micros())
	if d.serial.dtr || d.serial.flight != 0 || d.logs.count != 1 {
		t.Fatal("bad reset state")
	}
	d.request(t, setup{0, 9, 1, 0, 0})
	if !d.busy || read32(keysAddr) != 0x030201 || read32(in3)&enable != 0 {
		t.Fatal("lost HID state or started serial before DTR")
	}
	d.setDTR(t, 1)
	d.event(in1, complete)
	d.event(in2, complete)
	if b := d.drainLogs(t); !json.Valid(b) || !bytes.Contains(b, bytes.Repeat([]byte("x"), 130)) {
		t.Fatalf("partial record after reset: %s", b)
	}
}

func TestSerialDMAFailure(t *testing.T) {
	d := serialFixture(t, 0)
	d.logs.Warn().Msg("queued")
	d.setDTR(t, 1)
	d.poll(micros())
	d.event(in3, 1<<2)
	d.update(report{2})
	d.poll(micros())
	if !d.serial.failed || !d.busy || read32(keysAddr) != 2 {
		t.Fatal("serial DMA error affected keyboard")
	}
}

func TestSerialReconfigurationDoesNotWait(t *testing.T) {
	d := serialFixture(t, 0)
	// Model an endpoint slow to disable, then a FIFO that hasn't flushed.
	// Both conditions must leave the polling loop free to service HID.
	d.serial.restart, d.serial.flush = logEP, logEP
	registers[in3] |= enable
	for i := 1; i <= 3; i++ {
		switch i {
		case 2:
			registers[in3] &^= enable
			registers[resetCtl] |= 1 << 5
		case 3:
			registers[resetCtl] &^= 1 << 5
		}
		before := clock
		d.update(report{byte(i)})
		d.poll(clock)
		if !d.busy || read32(keysAddr) != uint32(i) || clock != before {
			t.Fatalf("HID stalled on serial reconfiguration at step %d", i)
		}
		d.event(in1, complete)
	}
	if d.serial.restart != 0 || d.serial.flush != 0 {
		t.Fatal("serial endpoint did not resume")
	}
}

func TestHIDPreemptsSerial(t *testing.T) {
	d := serialFixture(t, 0)
	d.logs.Info().Msg(strings.Repeat("x", 100))

	// A serial open and a completed OUT packet must be acknowledged even
	// when the keyboard owns the next transfer opportunity.
	d.update(report{1})
	d.poll(micros())
	d.setDTR(t, 1)
	d.event(out3, complete)
	if !d.serial.notify || !d.serial.rearmOUT || read32(out3)&enable != 0 ||
		read32(in2)&enable != 0 || d.serial.size != 0 {
		t.Fatal("started CDC while waiting for the first keyboard poll")
	}

	// A pending release extends priority even past a missed host poll.
	d.update(report{})
	clock += 2000
	d.poll(micros())
	if d.serial.notifying || read32(out3)&enable != 0 || d.serial.size != 0 {
		t.Fatal("serial overtook a queued release")
	}
	d.event(in1, complete)
	if !d.busy || d.pending || read32(keysAddr) != 0 || d.serial.notifying || d.serial.size != 0 {
		t.Fatal("did not submit the release ahead of serial")
	}
	d.event(in1, complete)
	if !d.serial.notifying || read32(out3)&enable == 0 {
		t.Fatal("deferred CDC endpoints did not resume")
	}

	// A key change between formatting and DMA must preempt even a ready
	// packet. HID needn't wait for an earlier serial transfer to finish.
	d.event(in2, complete)
	if d.serial.size == 0 || d.serial.flight != 0 {
		t.Fatal("expected a formatted but unsent log record")
	}
	d.update(report{2})
	d.poll(micros())
	if !d.busy || d.serial.flight != 0 {
		t.Fatal("serial overtook key press")
	}
	d.event(in1, complete)
	if d.serial.flight != 63 {
		t.Fatal("log transfer did not start after HID completion")
	}
	first := dmaBytes(logAddr, 63)
	d.update(report{})
	d.event(in3, complete)
	if !d.busy || d.serial.flight != 0 || d.serial.offset != len(first) {
		t.Fatal("expected a serial acknowledgement and no new packet")
	}
	d.event(in1, complete)
	if line := append(first, d.drainLogs(t)...); !json.Valid(line) {
		t.Fatalf("interrupted log record %q", line)
	}
}

func TestHIDPriorityInterval(t *testing.T) {
	for _, tt := range []struct{ status, interval uint32 }{{0, 125}, {2, 1000}} {
		d := serialFixture(t, tt.status)
		d.setDTR(t, 1)
		d.event(in2, complete)
		d.logs.Info().Msg("keyboard not polled")
		d.update(report{1})
		start := ^uint32(0) - 50
		d.poll(start)
		d.poll(start + tt.interval - 1)
		if !d.busy || d.serial.size != 0 || d.serial.flight != 0 {
			t.Fatalf("serial started before %d us", tt.interval)
		}
		// If the host never reads the keyboard, the serial port still works.
		d.poll(start + tt.interval)
		d.poll(start + tt.interval + 1)
		if !d.busy || d.serial.flight == 0 || read32(keysAddr) != 1 {
			t.Fatalf("idle HID endpoint starved serial after %d us", tt.interval)
		}
	}
}

func TestUploadDrainsPacket(t *testing.T) {
	for _, speed := range []uint32{0, 2} {
		d := serialFixture(t, speed)
		d.setDTR(t, 1)
		d.event(in2, complete)
		s := &d.serial
		s.z = zmodem.New(firmwareimage.MaxSize, false)
		// Header search can consume the whole packet without a reply.
		for i := uint32(0); i < d.bulkSize(); i += 4 {
			registers[commandAddr+i] = 0x2a2a2a2a
		}
		d.update(report{1})
		d.poll(micros())
		registers[out3+epSize] = 0
		d.event(out3, complete)
		if s.rearmOUT || read32(out3)&enable == 0 {
			t.Fatalf("bulk size %d: OUT stalled at byte %d", d.bulkSize(), s.rxPos)
		}
	}
}

func TestUploadPausesMidWord(t *testing.T) {
	d := serialFixture(t, 0)
	d.setDTR(t, 1)
	d.event(in2, complete)
	s := &d.serial
	s.z = zmodem.New(firmwareimage.MaxSize, false)
	// Model an outstanding storage write after three bytes of a packet.
	s.z.Event = zmodem.Write
	s.rxPos, s.rxSize, s.rearmOUT = 3, 12, true
	d.poll(micros())
	if s.rearmOUT || s.rxPos != 3 || read32(out3+epDMA) != busAlias|(commandAddr+512) {
		t.Fatalf("lost write boundary at byte %d", s.rxPos)
	}
	registers[commandAddr+512] = 0x2a2a2a2a
	registers[out3+epSize] = d.bulkSize() - 4
	d.event(out3, complete)
	if !s.rearmOUT || s.rxPos != 3 || s.queuedBytes != 4 || read32(out3)&enable != 0 {
		t.Fatal("two occupied slots must backpressure the host")
	}
	s.z.Event = zmodem.Receiving
	d.poll(micros())
	if !s.rearmOUT || s.rxPos != 12 {
		t.Fatalf("did not resume after write at byte %d", s.rxPos)
	}
	d.poll(micros())
	if s.rearmOUT || s.rxOffset != 512 || s.rxPos != 4 || read32(out3+epDMA) != busAlias|commandAddr {
		t.Fatal("queued packet did not drain in order")
	}
}
