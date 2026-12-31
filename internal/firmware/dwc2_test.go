package firmware

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func dmaBytes(addr uint32, n int) []byte {
	var buf [64]byte
	for i := 0; i < n; i += 4 {
		binary.LittleEndian.PutUint32(buf[i:], read32(addr+uint32(i)))
	}
	return buf[:n]
}

func (d *controller) event(ep uint32, event uint32) {
	registers[interrupts] = inEvent
	if ep == out0 || ep == out3 {
		registers[interrupts] = outEvent
	}
	registers[ep+epInt] = event
	registers[ep] &^= enable
	d.poll(micros())
	registers[interrupts] = 0
}

func (d *controller) setupPacket(t *testing.T, s setup) {
	t.Helper()
	if read32(out0)&enable == 0 || read32(out0+epDMA) != busAlias|rxAddr ||
		read32(out0+epSize)>>29 == 0 {
		t.Fatal("EP0 unarmed")
	}
	registers[rxAddr] = uint32(s.kind) | uint32(s.request)<<8 | uint32(s.value)<<16
	registers[rxAddr+4] = uint32(s.index) | uint32(s.length)<<16
	d.event(out0, setupDone|complete)
}

func (d *controller) request(t *testing.T, s setup) []byte {
	t.Helper()
	d.setupPacket(t, s)
	if read32(in0)&epStall != 0 {
		return nil
	}
	data := []byte{}
	for {
		if read32(in0)&enable == 0 || read32(in0+epDMA) != busAlias|txAddr {
			t.Fatal("no IN reply")
		}
		n := int(read32(in0+epSize) & 0x7f)
		if n > 64 || n+len(data) > int(s.length) {
			t.Fatal("invalid reply length", n)
		}
		data = append(data, dmaBytes(txAddr, n)...)
		d.event(in0, complete)
		if n < 64 || len(data) == int(s.length) {
			break
		}
	}
	if s.kind&0x80 != 0 {
		if read32(out0+epSize) != onePacket {
			t.Fatal("no status stage")
		}
		d.event(out0, complete)
	}
	return data
}

func TestUSBStartupWithBusyAHB(t *testing.T) {
	// USB boot may leave AHB busy. The simulated reset makes it idle.
	registers = map[uint32]uint32{resetCtl: 0, usbConfig: 1 << 29, devCtl: softDisconnect}
	var d controller
	if !d.init() || read32(usbConfig)&(3<<29) != 1<<30 || read32(devCtl)&softDisconnect != 0 {
		t.Fatal("failed to reset and reconnect in peripheral mode")
	}
}

func TestEnumerationAndRollover(t *testing.T) {
	registers = map[uint32]uint32{resetCtl: 1 << 31}
	var d controller
	if !d.init() {
		t.Fatal("controller startup")
	}
	registers[interrupts] = busReset | enumDone
	d.poll(0)
	d.poll(1)
	if b := d.request(t, setup{0x80, 6, 0x100, 0, 8}); len(b) != 8 || b[7] != 64 {
		t.Fatal("short device descriptor", b)
	}
	if b := d.request(t, setup{0, 5, 39, 0, 0}); b == nil || read32(devConfig)&addrMask != 39<<4 {
		t.Fatal("address")
	}
	for _, id := range []uint16{0x0100, 0x0200, 0x0300, 0x0301, 0x0600, 0x0700} {
		b := d.request(t, setup{0x80, 6, id, 0, 255})
		if len(b) < 2 || b[1] != byte(id>>8) {
			t.Fatalf("bad descriptor %x: %x", id, b)
		}
		if id == 0x0200 || id == 0x0700 {
			if len(b) != 100 || b[2] != 100 || b[4] != 3 || b[14] != 3 || b[15] != 0 || b[16] != 0 || int(b[25]) != len(hidReport) || b[29] != 0x81 || b[31] != 16 || b[33] != 1 {
				t.Fatalf("bad HID config %x", b)
			}
		} else if int(b[0]) != len(b) {
			t.Fatalf("bad length for %04x", id)
		}
	}
	if d.request(t, setup{0x80, 6, 0x03ee, 0, 255}) != nil {
		t.Fatal("unsupported descriptor")
	}
	if b := d.request(t, setup{0x81, 6, 0x2200, 0, 255}); !bytes.Equal(b, hidReport[:]) {
		t.Fatal("report descriptor")
	}

	// The initial IN packet is busy while both players press all buttons
	// plus two directions each. Neither the old nor new DMA buffer may tear.
	if b := d.request(t, setup{0, 9, 1, 0, 0}); b == nil || !d.busy {
		t.Fatal("configuration")
	}
	w, _ := parseWiring(example)
	chord := w.mask &^ (1<<w.pins[1] | 1<<w.pins[2] | 1<<w.pins[8] | 1<<w.pins[11])
	d.update(w.encode(1 << w.pins[4]))
	d.poll(100)
	d.update(w.encode(chord))
	d.poll(102)
	if !bytes.Equal(dmaBytes(keysAddr, 16), make([]byte, 16)) {
		t.Fatal("overwrote in-flight DMA")
	}
	d.event(in1, complete)
	if read32(in1+epSize) != 1<<29|onePacket|16 || read32(in1+epDMA) != busAlias|keysAddr {
		t.Fatal("expected one 16-byte interrupt transfer")
	}
	want := report{0x05, 0x90, 0x02, 0x50, 0xc0, 0, 0x10, 0, 0, 0, 0x80, 4}
	if got := dmaBytes(keysAddr, 16); !bytes.Equal(got, want[:]) {
		t.Fatalf("12 keys: %x, want %x", got, want)
	}
	if b := d.request(t, setup{0xa1, 1, 0x100, 0, 16}); !bytes.Equal(b, want[:]) {
		t.Fatal("GET_REPORT", b)
	}
	d.event(in1, complete)
	if d.busy {
		t.Fatal("unexpected repeat")
	}
	registers[interrupts] = busReset
	d.poll(103)
	if d.busy || d.configuration != 0 || read32(devConfig)&addrMask != 0 {
		t.Fatal("reset")
	}
	d.request(t, setup{0, 9, 1, 0, 0})
	if !d.busy || !bytes.Equal(dmaBytes(keysAddr, 16), want[:]) {
		t.Fatal("held on reconnect")
	}
	d.update(report{})
	d.event(in1, complete)
	if !bytes.Equal(dmaBytes(keysAddr, 16), make([]byte, 16)) {
		t.Fatal("stuck key")
	}
}

func TestIdleAndHalt(t *testing.T) {
	k := controller{keyboard: keyboard{configuration: 1, lastSent: ^uint32(0) - 10}}
	k.control(setup{0x21, 10, 2 << 8, 0, 0})
	if k.due(7988) || !k.due(7989) {
		t.Fatal("idle period")
	}
	k.control(setup{2, 3, 0, 0x81, 0})
	if k.due(9000) {
		t.Fatal("halt ignored")
	}
	k.control(setup{2, 1, 0, 0x81, 0})
	if !k.due(9000) {
		t.Fatal("missing resync")
	}
	k.control(setup{0, 9, 0, 0, 0})
	if k.due(9000) {
		t.Fatal("deconfigured")
	}
}
