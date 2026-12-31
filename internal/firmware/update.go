package firmware

import (
	"bytes"

	"github.com/soypat/lfs"
	"github.com/tobias-/mamebox-control/internal/firmwareimage"
	"github.com/tobias-/mamebox-control/internal/zmodem"
)

const abortZ = "\x18\x18\x18\x18\x18\x18\x18\x18\x08\x08\x08\x08\x08\x08\x08\x08\r\n"

type upload struct {
	rx   *zmodem.Receiver
	file *lfs.File
}

func (m *bootManager) queue(id slot) string {
	s := m.selection
	s.next = id
	if !m.publish(s) {
		return "Cannot verify boot selection. Check the SD card.\r\n"
	}
	if id == noSlot {
		return "Pending trial cancelled.\r\n"
	}
	return "Selected " + id.name() + " for next boot. Type reboot or power cycle when ready.\r\n"
}

func (m *bootManager) unavailable() string {
	switch {
	case m.vol == nil:
		return "Firmware updates require a working LittleFS partition.\r\n"
	case m.trial:
		return "Wait for firmware confirmation.\r\n"
	case m.next != noSlot:
		return "Trial already queued. Type cancel to clear it.\r\n"
	}
	return ""
}

// Only the separate reboot command requests an immediate reset.
func (p *panel) updates(s *serialPort, now uint32) {
	m := &p.boot
	if m.restarting {
		s.cmd = 0
		if now-m.restartAt > 500000 || (!s.replying() && now-m.restartAt > 50000) {
			reboot()
		}
		return
	}
	if s.draining && now-s.lastRX > 500000 {
		s.draining = false
	}
	if s.z != nil || p.transfer != nil {
		p.receiveUpload(s, now)
		return
	}
	cmd := s.cmd
	switch cmd {
	case cmdVersion:
		s.reply = m.status()
	case cmdReboot:
		m.restarting, m.restartAt = true, now
		s.reply = "Rebooting.\r\n"
	case cmdCancel:
		if m.vol == nil || m.next == noSlot {
			return
		}
		s.reply = m.queue(noSlot)
	case cmdRollback, cmdUpload:
		if msg := m.unavailable(); msg != "" {
			s.reply = msg
		} else if cmd == cmdUpload {
			s.z = zmodem.New(firmwareimage.MaxSize, true)
			s.lastRX = now
		} else if m.previous == noSlot {
			s.reply = "No previous firmware.\r\n"
		} else {
			s.reply = m.queue(m.previous)
		}
	default:
		return
	}
	s.cmd = 0
}

// Storage calls may recursively service USB but never run this handler.
// The receiver holds the DMA cursor at the event until storage catches up.
func (p *panel) receiveUpload(s *serialPort, now uint32) {
	r, m := s.z, &p.boot
	if p.transfer == nil {
		if msg := m.unavailable(); msg != "" {
			s.z, s.reply, s.draining = nil, abortZ+msg, true
			return
		}
		p.transfer = &upload{rx: r}
	}
	u := p.transfer
	if r != u.rx || !s.dtr || s.failed || now-s.lastRX > 60000000 {
		p.abortUpload(s, "Transfer cancelled or timed out.")
		return
	}
	switch r.Event {
	case zmodem.Receiving:
		return
	case zmodem.Open:
		f := new(lfs.File)
		if r.Size < firmwareimage.MinSize || m.vol.fs.OpenFile(f, uploadTemp, lfs.Create|lfs.WriteOnly|lfs.Truncate) != nil {
			p.abortUpload(s, "Expected kernel.img or cannot open temporary file.")
			return
		}
		u.file = f
	case zmodem.Write:
		n, err := u.file.Write(r.Data())
		if err != nil || n != len(r.Data()) {
			p.abortUpload(s, "Temporary image write failed.")
			return
		}
	case zmodem.Close:
		f := u.file
		u.file = nil
		err := f.Sync()
		if f.Close() != nil || err != nil {
			p.abortUpload(s, "Cannot flush temporary image.")
			return
		}
	case zmodem.Done:
		// The sender can close its port after OO. Installation continues
		// independently and version reports the persisted selection.
		s.z, p.transfer = nil, nil
		s.interactive = true
		s.reply = "\r\nReceived. Verifying and installing, keep power connected.\r\n"
		result := m.install()
		s.interactive = false
		if s.dtr && !s.failed {
			s.reply = result
		}
		return
	default:
		p.abortUpload(s, "Invalid or cancelled ZMODEM transfer.")
		return
	}
	r.Accept()
}

func (p *panel) abortUpload(s *serialPort, reason string) {
	u := p.transfer
	p.transfer = nil
	if u.file != nil {
		if err := u.file.Close(); err != nil {
			log.Warn().Msg("Upload close failed")
		}
	}
	p.boot.vol.discardUpload()
	if s.z == u.rx {
		s.z, s.draining, s.lastRX = nil, true, micros()
		if s.dtr && !s.failed {
			s.reply = abortZ + reason + "\r\n"
		}
	}
}

func (v *volume) discardUpload() {
	if err := v.fs.Remove(uploadTemp); err != nil {
		log.Debug().Msg("No upload removed")
	}
}

// Reopen and verify the completed staging file before touching any image
// slot. Copy from that verified snapshot, then verify the destination.
func (m *bootManager) install() string {
	v := m.vol
	defer v.discardUpload()
	img := v.readImage(uploadTemp)
	if img == nil {
		return "Invalid Pi Zero firmware image. Boot unchanged.\r\n"
	}
	id := m.spare()
	var f lfs.File
	if v.fs.OpenFile(&f, id.name(), lfs.Create|lfs.WriteOnly|lfs.Truncate) != nil {
		return "Cannot open spare firmware slot.\r\n"
	}
	n, err := f.Write(img)
	ok := err == nil && n == len(img) && f.Sync() == nil
	if f.Close() != nil || !ok || !v.matches(id.name(), img) {
		return "Firmware copy or verification failed. Boot unchanged.\r\n"
	}
	return m.queue(id)
}

// Verify every byte without a second image-sized allocation. Each SD read
// also services the keyboard between sectors.
func (v *volume) matches(path string, img []byte) bool {
	var f lfs.File
	if v.fs.OpenFile(&f, path, lfs.ReadOnly) != nil {
		return false
	}
	ok := f.Size() == int64(len(img))
	var buf [4096]byte
	for ok && len(img) > 0 {
		want := min(len(img), len(buf))
		n, err := f.Read(buf[:want])
		ok = err == nil && n == want && bytes.Equal(buf[:n], img[:want])
		img = img[want:]
	}
	return f.Close() == nil && ok
}
