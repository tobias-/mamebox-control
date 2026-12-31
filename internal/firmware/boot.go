package firmware

import (
	"errors"
	"hash/crc32"
	"io/fs"

	"github.com/soypat/lfs"
	"github.com/tobias-/mamebox-control/internal/firmwareimage"
)

var (
	buildVersion  = "dev"
	buildRevision = "unknown"
)

type slot byte

// Two retained generations and one spare on FAT32. The initial kernel
// occupies an ordinary slot, eligible for reuse like every later build.
const (
	noSlot slot = iota
	slotA
	slotB
	slotC
	bootName  = "boot.bin"
	bootMagic = "MBBOOT03"
)

func (s slot) name() string {
	return [...]string{"none", "kernel_a.img", "kernel_b.img", "kernel_c.img"}[s]
}

type selection struct {
	active, previous, next slot
	starting               bool // An ordinary boot with a fallback has not reached healthy HID yet.
}

func (s selection) valid() bool {
	return s.active >= slotA && s.active <= slotC && s.previous <= slotC && s.next <= slotC &&
		s.previous != s.active && s.next != s.active &&
		(!s.starting || s.previous != noSlot && s.next == noSlot)
}

func (s selection) spare() slot {
	for i := slotA; i <= slotC; i++ {
		if i != s.active && i != s.previous {
			return i
		}
	}
	return noSlot
}

type bootManager struct {
	vol *volume
	selection
	running      slot
	trial        bool
	healthySince uint32
	restarting   bool
	restartAt    uint32
}

func (v *volume) readSelection() (selection, bool) {
	var file lfs.File
	if err := v.fs.OpenFile(&file, bootName, lfs.ReadOnly); err != nil {
		return selection{active: slotA}, errors.Is(err, fs.ErrNotExist)
	}
	var b [16]byte
	size := file.Size()
	n, err := file.Read(b[:])
	if file.Close() != nil || size != int64(len(b)) || n != len(b) || err != nil ||
		le.Uint32(b[12:]) != crc32.ChecksumIEEE(b[:12]) {
		return selection{}, false
	}
	// Previous experimental builds had different slot assignments.
	// A fresh installation always starts with the packaged slot A.
	if string(b[:8]) == "MBBOOT01" || string(b[:8]) == "MBBOOT02" {
		return selection{active: slotA}, true
	}
	s := selection{active: slot(b[8]), previous: slot(b[9]), next: slot(b[10]), starting: b[11] == 1}
	return s, string(b[:8]) == bootMagic && b[11] <= 1 && s.valid()
}

// Publish a single CRC-protected record by atomic LittleFS rename. A
// reset before the rename leaves the last confirmed selection intact.
func (m *bootManager) publish(s selection) bool {
	if m.vol == nil || !s.valid() {
		return false
	}
	var b [16]byte
	copy(b[:], bootMagic)
	b[8], b[9], b[10] = byte(s.active), byte(s.previous), byte(s.next)
	if s.starting {
		b[11] = 1
	}
	le.PutUint32(b[12:], crc32.ChecksumIEEE(b[:12]))
	if !m.vol.atomicWrite(bootTemp, bootName, b[:]) {
		m.vol = nil // Outcome uncertain. Don't allow another write until reboot.
		return false
	}
	m.selection = s
	return true
}

func (v *volume) readImage(path string) []byte {
	var f lfs.File
	if v.fs.OpenFile(&f, path, lfs.ReadOnly) != nil {
		return nil
	}
	size := f.Size()
	var img []byte
	if size >= firmwareimage.MinSize && size <= firmwareimage.MaxSize {
		img = make([]byte, size)
	}
	n, err := f.Read(img)
	if f.Close() != nil || err != nil || n != len(img) || !firmwareimage.Valid(img, v.poll) {
		return nil
	}
	return img
}

const (
	handoffMagic = 0x4d420000
	watchdogFlag = 0x100
)

// The boot selector never provisions an SD card or runs the application.
// On an unprovisioned card it starts A. The application creates LittleFS.
func bootImage(card blockDevice) []byte {
	var mbr sector
	if !card.read(0, &mbr) || le.Uint16(mbr[510:]) != 0xaa55 {
		return nil
	}
	p := mbr[partitionTable:]
	boot := le.Uint32(p[8:])
	if boot == 0 || boot > ^uint32(0)-bootCount-dataCount || le.Uint32(p[12:]) != bootCount ||
		(p[4] != 0xb && p[4] != 0xc) || [2 * entrySize]byte(p[2*entrySize:]) != [2 * entrySize]byte{} {
		return nil
	}
	v := &volume{card: card, start: boot + bootCount}
	second := p[entrySize : 2*entrySize]
	if [entrySize]byte(second) == [entrySize]byte{} {
		return v.load(slotA, false)
	}
	if second[0] != 0 || second[4] != lfsType || le.Uint32(second[8:]) != v.start || le.Uint32(second[12:]) != dataCount ||
		v.fs.Mount(v, pageBytes, eraseSize, lfs.ModeRW) != nil {
		return nil
	}
	s, ok := v.readSelection()
	if !ok {
		return nil
	}
	m := bootManager{vol: v, selection: s}
	// Consume a trial before jumping so a reset always returns to the
	// confirmed image, including a failure before Go starts.
	if id := s.next; id != noSlot {
		s.next = noSlot
		if m.publish(s) {
			if img := v.load(id, true); img != nil {
				return img
			}
		}
	}
	// A confirmed kernel can also fail on a later boot. Persist the
	// attempt before entering it and clear it only after healthy HID.
	if !s.starting {
		s.starting = s.previous != noSlot
		if img := v.load(s.active, s.starting); img != nil {
			if s.starting && !m.publish(s) {
				return nil
			}
			return img
		}
	}
	// Interrupted startup or damaged file. Retire the failed choice
	// instead of bouncing between two broken kernels forever.
	if s.previous != noSlot {
		if img := v.load(s.previous, false); img != nil && m.publish(selection{active: s.previous}) {
			return img
		}
	}
	return nil
}

func (v *volume) load(id slot, watchdog bool) []byte {
	img := v.readKernel(id)
	if img != nil {
		word := handoffMagic | uint32(id)
		if watchdog {
			word |= watchdogFlag
		}
		le.PutUint32(img[firmwareimage.Handoff:], word)
	}
	return img
}

// Only the application consumes the handoff. A directly booted kernel
// cannot safely update slots because no selector would apply its choice.
func (m *bootManager) attach(v *volume, handoff uint32) {
	id := slot(handoff)
	if handoff&^(watchdogFlag|255) != handoffMagic || id < slotA || id > slotC {
		return
	}
	s, ok := v.readSelection()
	trial := s.active != id
	armed := handoff&watchdogFlag != 0
	if !ok || armed != (s.starting || trial) || (s.starting && trial) {
		return
	}
	*m = bootManager{vol: v, selection: s, running: id, trial: trial}
}

func (m *bootManager) confirming() bool { return m.trial || m.starting }

func (m *bootManager) confirm(now uint32, healthy bool) {
	if !healthy {
		m.healthySince = 0
		return
	}
	if m.healthySince == 0 {
		m.healthySince = now
		return
	}
	if now-m.healthySince < 3000000 {
		return
	}
	s := m.selection
	s.starting = false
	if m.trial {
		s = selection{active: m.running, previous: m.active}
	}
	if m.publish(s) {
		stopWatchdog()
		m.trial = false
		log.Info().Msg("Firmware startup confirmed")
	} else {
		log.Error().Msg("Startup confirmation failed. Watchdog will revert")
		m.vol = nil
	}
}

func (m *bootManager) status() string {
	msg := "MAMEbox " + buildVersion + " (" + buildRevision + ") running="
	if m.running == noSlot {
		return msg + "standalone updates unavailable\r\n"
	}
	msg += m.running.name()
	if m.trial {
		msg += " (trial)"
	} else if m.starting {
		msg += " (starting)"
	}
	if m.vol == nil {
		return msg + " updates unavailable\r\n"
	}
	next := m.next
	if next == noSlot {
		next = m.active
	}
	return msg + " confirmed=" + m.active.name() + " previous=" + m.previous.name() + " next=" + next.name() + "\r\n"
}
