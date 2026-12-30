package firmware

// A terminal command is one ASCII line. Read at most one DMA word per
// scan and never echo host data (including modem probes and local echo).
type command byte

const (
	cmdSetup command = iota + 1
	cmdSetup3
	cmdSave
	cmdUndo
	cmdCancel
	cmdHelp
)

type terminal struct {
	rxSize, rxPos uint32
	input         [16]byte
	n             int
	bad           bool
	cmd           command
	interactive   bool
	reply         string
}

func (t *terminal) receiveWord() {
	word := read32(commandAddr + t.rxPos)
	for i := 0; i < 4 && t.rxPos < t.rxSize; i++ {
		t.feed(byte(word))
		t.rxPos++
		word >>= 8
	}
}

func (t *terminal) feed(c byte) {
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
