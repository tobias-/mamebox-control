//go:build !tamago

package firmware

import (
	"os"

	"github.com/tobias-/mamebox-control/internal/logging"
)

var log = logging.New(os.Stderr)

// A small register model for host tests. Hardware status is injected by
// the tests, allowing EP0 control transfers and EP1 backpressure to overlap.
var registers = map[uint32]uint32{}
var clock uint32
var pullMasks [3]uint32

func read32(addr uint32) uint32 { return registers[addr] }
func write32(addr, v uint32) {
	switch addr {
	case gpio + 0x98:
		// Latch the requested BCM2835 bias on the clocked lines.
		pullMasks[read32(gpio+0x94)] |= v
	case resetCtl:
		registers[addr] = 1 << 31
	case in0 + epInt, in1 + epInt, in2 + epInt, in3 + epInt, out0 + epInt, out3 + epInt, interrupts:
		registers[addr] &^= v
	default:
		if (addr == in1 || addr == in2 || addr == in3 || addr == out3) && v&disable != 0 {
			v &^= enable | disable
		}
		registers[addr] = v
	}
}
func micros() uint32   { clock++; return clock }
func waitUS(us uint32) { clock += us }
func led(_ bool)       {}
func fault(n int)      { panic(n) }

func stopWatchdog() {}
func reboot()       { panic("reboot") }
