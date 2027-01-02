//go:build !bootselector

package firmware

import (
	"strings"

	"github.com/tobias-/mamebox-control/internal/firmwareimage"
	"github.com/tobias-/mamebox-control/internal/zmodem"
)

const abortZ = "\x18\x18\x18\x18\x18\x18\x18\x18\x08\x08\x08\x08\x08\x08\x08\x08\r\n"

type upload struct {
	rx     *zmodem.Receiver
	image  []byte
	closed bool
}

// Allocate once using the declared size. Never grow the buffer on input.
func (u *upload) begin(size uint32) bool {
	if u.image != nil || size < firmwareimage.MinSize || size > firmwareimage.MaxSize || size%4 != 0 {
		return false
	}
	u.image = make([]byte, 0, size)
	return true
}

func (u *upload) add(data []byte) bool {
	if u.image == nil || u.closed || len(data) > cap(u.image)-len(u.image) {
		return false
	}
	u.image = append(u.image, data...)
	return true
}

func (m *bootManager) queue(id slot) string {
	return m.queueBuild(id, "")
}

func (m *bootManager) queueBuild(id slot, target string) string {
	if m.vol == nil {
		return "Cannot verify boot selection. Check the SD card.\r\n"
	}
	rows, readable := m.historyRows()
	s := m.selection
	s.next = id
	if !m.publish(s) {
		return "Cannot verify boot selection. Check the SD card.\r\n"
	}
	if id == noSlot {
		if readable && len(rows) > 0 && strings.HasSuffix(rows[0], " pending") {
			rows[0] = strings.TrimSuffix(rows[0], " pending") + " cancelled"
			m.saveHistory(rows)
		}
		return "Pending trial cancelled.\r\n"
	}
	if readable {
		kind := "upload"
		if id == m.previous {
			kind = "rollback"
		}
		m.addHistory(rows, id, kind, target+"pending")
	}
	return "Selected " + id.name() + " for next boot. Type reboot or power cycle when ready.\r\n"
}

func (m *bootManager) unavailable() string {
	switch {
	case m.vol == nil:
		return "Firmware updates require a working LittleFS partition.\r\n"
	case m.confirming():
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
	case cmdHistory:
		s.reply = m.history()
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
// Copy each accepted subpacket before returning its buffer to ZMODEM.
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
		if !u.begin(r.Size) {
			p.abortUpload(s, "Expected one kernel.img with a valid size.")
			return
		}
	case zmodem.Write:
		if !u.add(r.Data()) {
			p.abortUpload(s, "Unexpected firmware data.")
			return
		}
	case zmodem.Close:
		if u.image == nil || len(u.image) != cap(u.image) || uint32(len(u.image)) != r.Size {
			p.abortUpload(s, "Incomplete firmware image.")
			return
		}
		u.closed = true
	case zmodem.Done:
		if !u.closed {
			p.abortUpload(s, "Missing firmware image.")
			return
		}
		// The sender can close its port after OO. Installation continues
		// independently and version reports the persisted selection.
		s.z, p.transfer = nil, nil
		// ZMODEM has released the port. Logs may flow during verification
		// and copying, but don't start a second receiver in an SD poll.
		s.installing = true
		s.reply = "\r\nReceived. Verifying and installing, keep power connected.\r\n"
		log.Info().Uint32("bytes", r.Size).Msg("ZMODEM transfer complete")
		result := m.install(u.image)
		s.installing = false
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
	p.boot.attempt(p.boot.spare(), "upload", reason)
	if s.z == u.rx {
		s.z, s.draining, s.lastRX = nil, true, micros()
		if s.dtr && !s.failed {
			s.reply = abortZ + reason + "\r\n"
		}
	}
}

// Verify the RAM image before touching any slot. copyKernel reads the
// spare slot back before we publish the new boot selection.
func (m *bootManager) install(img []byte) string {
	v := m.vol
	if !firmwareimage.Valid(img, v.poll) {
		m.attempt(m.spare(), "upload", "invalid image")
		return "Invalid Pi Zero firmware image. Boot unchanged.\r\n"
	}
	id := m.spare()
	if !v.copyKernel(id, img) {
		m.attempt(id, "upload", "copy or verification failed")
		return "Cannot copy or verify FAT32 kernel. Check the boot slot files. Boot unchanged.\r\n"
	}
	log.Info().Uint8("slot", uint8(id)).Msg("Verified FAT32 firmware copy")
	version, revision := firmwareimage.Build(img)
	return m.queueBuild(id, "target="+historyLabel(version)+"@"+historyLabel(revision)+" ")
}
