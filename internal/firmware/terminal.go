package firmware

import (
	"github.com/tobias-/mamebox-control/internal/firmwareimage"
	"github.com/tobias-/mamebox-control/internal/zmodem"
)

// A terminal command is one ASCII line. Read at most one DMA word per
// scan and never echo host data (including modem probes and local echo).
type command byte

const (
	cmdSetup command = iota + 1
	cmdSetup3
	cmdSave
	cmdUndo
	cmdCancel
	cmdStat
	cmdHelp
	cmdUpload
	cmdRollback
	cmdVersion
	cmdHistory
	cmdReboot
)

type terminal struct {
	z              *zmodem.Receiver
	prefix, lastRX uint32
	draining       bool
	rxSize, rxPos  uint32
	input          [16]byte
	n              int
	bad            bool
	cmd            command
	interactive    bool
	installing     bool
	reply          string
}

func (t *terminal) receiveWord(now uint32) {
	if t.draining {
		t.rxPos = t.rxSize
		t.lastRX = now
		return
	}
	// A ZMODEM event can stop input in the middle of a DMA word.
	off := t.rxPos & 3
	word := read32(commandAddr+t.rxPos-off) >> (8 * off)
	for i := off; i < 4 && t.rxPos < t.rxSize; i++ {
		if t.z != nil && (t.z.Event != zmodem.Receiving || t.z.Reply != "") {
			break
		}
		t.lastRX = now
		t.feed(byte(word))
		t.rxPos++
		word >>= 8
	}
}

func (t *terminal) feed(c byte) {
	if t.z != nil {
		t.z.Feed(c)
		return
	}
	// sz usually sends "rz" followed by a ZRQINIT hex header. Detect
	// the header even when split across USB packets or sent without rz.
	t.prefix = t.prefix<<8 | uint32(c)
	if t.prefix == 0x2a2a1842 && !t.interactive && !t.installing && t.cmd == 0 {
		t.n, t.bad = 0, false
		t.z = zmodem.New(firmwareimage.MaxSize, false)
		for _, b := range []byte("**\x18B") {
			t.z.Feed(b)
		}
		return
	}
	switch c {
	case 3: // Ctrl+C
		t.n, t.bad = 0, false
		t.cmd = cmdCancel
	case 8, 127:
		if t.n > 0 {
			t.n--
		}
	case '\r', '\n':
		if !t.bad && t.n > 0 && t.cmd == 0 {
			switch string(t.input[:t.n]) {
			case "setup", "setup 2":
				t.cmd = cmdSetup
			case "setup 3":
				t.cmd = cmdSetup3
			case "save":
				t.cmd = cmdSave
			case "undo":
				t.cmd = cmdUndo
			case "cancel":
				t.cmd = cmdCancel
			case "upload":
				t.cmd = cmdUpload
			case "rollback":
				t.cmd = cmdRollback
			case "stat":
				t.cmd = cmdStat
			case "history":
				t.cmd = cmdHistory
			case "version":
				t.cmd = cmdVersion
			case "reboot":
				t.cmd = cmdReboot
			case "help":
				t.cmd = cmdHelp
			}
		}
		t.n, t.bad = 0, false
	default:
		if c < 32 || c > 126 || t.n == len(t.input) {
			t.bad = true
			return
		}
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		t.input[t.n] = c
		t.n++
	}
}

func (s *serialPort) replying() bool { return s.reply != "" || s.sendingReply }
