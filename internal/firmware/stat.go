//go:build !bootselector

package firmware

import (
	"strconv"
	"strings"
)

// Physical J8 header positions indexed by BCM GPIO. GPIO0/1 are reserved.
var j8Pin = [...]uint8{
	2: 3, 5, 7, 29, 31, 26, 24, 21, 19, 23, 32, 33, 8, 10,
	36, 11, 12, 35, 38, 40, 15, 16, 18, 22, 37, 13,
}

// Report one instantaneous GPIO sample without changing pulls or debounce state.
func (p *panel) pinStatus(high uint32) string {
	mask, low, pins := p.w.mask, p.w.low, p.w.pins
	if p.setup.mask != 0 {
		mask, low, pins = p.setup.mask, p.setup.mask, p.setup.pins
	}
	var changed uint32
	if p.haveStat {
		changed = high ^ p.lastStat
	}
	p.lastStat, p.haveStat = high, true

	var b strings.Builder
	b.Grow(1400)
	b.WriteString("BCM  J8  Changed  Level  State     Control\r\n")
	for pin := 2; pin <= 27; pin++ {
		bit := uint32(1) << pin
		if pin < 10 {
			b.WriteByte(' ')
		}
		b.WriteString(strconv.Itoa(pin))
		b.WriteString("   ")
		if j8Pin[pin] < 10 {
			b.WriteByte(' ')
		}
		b.WriteString(strconv.Itoa(int(j8Pin[pin])))
		if changed&bit != 0 {
			b.WriteString("  YES    ")
		} else {
			b.WriteString("  -      ")
		}
		if high&bit != 0 {
			b.WriteString("  HIGH   ")
		} else {
			b.WriteString("  LOW    ")
		}
		if mask&bit == 0 {
			b.WriteString("-         Unmapped\r\n")
			continue
		}
		if (high^low)&bit != 0 {
			b.WriteString("Pressed   ")
		} else {
			b.WriteString("Released  ")
		}
		name := "Unmapped"
		for i, mapped := range pins {
			if int(mapped) == pin {
				name = "Player " + strconv.Itoa(1+i/8) + " " + controls[i%8]
				break
			}
		}
		b.WriteString(name)
		b.WriteString("\r\n")
	}
	return b.String()
}
