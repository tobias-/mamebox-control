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

// The FAT kernel always starts first and remains a recovery image. Two
// generations live on FAT32. A third name is scratch space so that an
// interrupted upload cannot replace either the current or previous image.
const (
	factory slot = iota
	slotA
	slotB
	slotC
	noSlot
	bootName  = "boot.bin"
	bootMagic = "MBBOOT02"
)

func (s slot) name() string {
	return [...]string{"factory", "kernel_a.img", "kernel_b.img", "kernel_c.img", "none"}[s]
}

type selection struct {
	active, previous, next slot
}

func (s selection) valid() bool {
	return s.active < noSlot && s.previous <= noSlot && s.next <= noSlot &&
		s.previous != s.active && s.next != s.active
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
		return selection{factory, noSlot, noSlot}, errors.Is(err, fs.ErrNotExist)
	}
	var b [16]byte
	size := file.Size()
	n, err := file.Read(b[:])
	if file.Close() != nil || size != int64(len(b)) || n != len(b) || err != nil ||
		le.Uint32(b[12:]) != crc32.ChecksumIEEE(b[:12]) {
		return selection{}, false
	}
	// The experimental LittleFS-only loader used different files for
	// these slot IDs. Never apply its selection to the FAT boot volume.
	if string(b[:8]) == "MBBOOT01" {
		return selection{factory, noSlot, noSlot}, true
	}
	s := selection{slot(b[8]), slot(b[9]), slot(b[10])}
	return s, string(b[:8]) == bootMagic && s.valid()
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
	trialFlag    = 0x100
)

// choose runs once in the FAT kernel and once more after a RAM handoff.
// Consume a one-shot request BEFORE jumping. If the trial crashes, the
// very next reset already selects the last confirmed image.
func (m *bootManager) choose(v *volume, handoff uint32) []byte {
	*m = bootManager{vol: v, selection: selection{factory, noSlot, noSlot}}
	var ok bool
	if m.selection, ok = v.readSelection(); !ok {
		log.Error().Msg("Invalid firmware selection. Booting recovery")
		m.vol = nil
		return nil
	}
	if handoff != 0 {
		id := slot(handoff)
		if handoff&^(trialFlag|255) != handoffMagic || id == factory || id >= noSlot {
			m.vol = nil
			return nil
		}
		m.running, m.trial = id, handoff&trialFlag != 0
		return nil
	}
	if id := m.next; id != noSlot {
		s := m.selection
		s.next = noSlot
		if m.publish(s) {
			if id == factory {
				m.trial = true
				return nil
			}
			if img := v.readKernel(id); img != nil {
				le.PutUint32(img[firmwareimage.Handoff:], handoffMagic|trialFlag|uint32(id))
				return img
			}
			log.Warn().Msg("Trial image invalid. Keeping confirmed firmware")
		}
	}
	if m.active == factory {
		return nil
	}
	if img := v.readKernel(m.active); img != nil {
		le.PutUint32(img[firmwareimage.Handoff:], handoffMagic|uint32(m.active))
		return img
	}
	log.Error().Msg("Confirmed firmware unreadable. Booting recovery")
	return nil
}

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
	if m.publish(selection{m.running, m.active, noSlot}) {
		stopWatchdog()
		m.trial = false
		log.Info().Msg("Firmware trial confirmed")
	} else {
		log.Error().Msg("Trial confirmation failed. Watchdog will revert")
		m.vol = nil
	}
}

func (m *bootManager) status() string {
	msg := "MAMEbox " + buildVersion + " (" + buildRevision + ") running=" + m.running.name()
	if m.trial {
		msg += " (trial)"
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
