//go:build tamago && arm

package firmware

import (
	_ "unsafe" // go:linkname supplies the TamaGo board hooks

	"github.com/usbarmory/tamago/arm"
)

// Pi Zero v1.3, BCM2835. Use fixed addresses even before Hwinit1: the Go
// runtime needs the RNG and clock earlier. Leave the UART off so GPIO14/15
// are safe to use as switch inputs too.
const (
	timerLow  = 0x20003004
	timerHigh = timerLow + 4
	rngBase   = 0x20104000
)

//go:linkname ramStart runtime/goos.RamStart
var ramStart uint32 = 0x100000

//go:linkname ramSize runtime/goos.RamSize
var ramSize uint32 = (448 - 1) << 20 // 512 MiB minus VideoCore and low memory

//go:linkname stackOffset runtime/goos.RamStackOffset
var stackOffset uint32 = 1 << 20

var cpu arm.CPU

//go:linkname initBoard runtime/goos.Hwinit1
func initBoard() {
	cpu.Init()
	extendedPages()
	cpu.InitMMU()
	cpu.EnableCache()
}

//go:linkname initRNG runtime/goos.InitRNG
func initRNG() {
	write32(rngBase+4, 0x40000)
	write32(rngBase, 1)
}

//go:linkname randomBytes runtime/goos.GetRandomData
func randomBytes(b []byte) {
	for len(b) != 0 {
		for read32(rngBase+4)>>24 == 0 {
		}
		word := read32(rngBase + 8)
		for i := 0; i < 4 && len(b) > 0; i++ {
			b[0] = byte(word)
			word >>= 8
			b = b[1:]
		}
	}
}

//go:linkname nanotime runtime/goos.Nanotime
//go:nosplit
func nanotime() int64 {
	for {
		hi := read32(timerHigh)
		lo := read32(timerLow)
		if hi == read32(timerHigh) {
			return (int64(hi)<<32 | int64(lo)) * 1000
		}
	}
}

//go:linkname printk runtime/goos.Printk
func printk(c byte) {}

func read32(addr uint32) uint32
func write32(addr, value uint32)
func extendedPages()

func micros() uint32 { return read32(timerLow) }

func waitUS(us uint32) {
	start := micros()
	for micros()-start < us {
	}
}

// GPIO47 drives the on-board activity LED, active low.
func initLED() {
	const fsel4 = gpio + 0x10
	write32(fsel4, read32(fsel4)&^(7<<21)|1<<21)
	led(false)
}

func led(on bool) {
	if on {
		write32(gpio+0x2c, 1<<15)
	} else {
		write32(gpio+0x20, 1<<15)
	}
}

func fault(n int) {
	for {
		for range n {
			led(true)
			waitUS(120000)
			led(false)
			waitUS(180000)
		}
		waitUS(1200000)
	}
}
