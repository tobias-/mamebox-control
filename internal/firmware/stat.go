//go:build !bootselector

package firmware

import (
	"strconv"
	"strings"
)

// BCM GPIO by physical J8 position. Skip power, ground and reserved GPIO0/1.
var bcmByJ8 = [...]uint8{
	3: 2, 5: 3, 7: 4, 8: 14, 10: 15, 11: 17, 12: 18, 13: 27,
	15: 22, 16: 23, 18: 24, 19: 10, 21: 9, 22: 25, 23: 11, 24: 8,
	26: 7, 29: 5, 31: 6, 32: 12, 33: 13, 35: 19, 36: 16, 37: 26,
	38: 20, 40: 21,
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
	for j8, gpio := range bcmByJ8 {
		if gpio == 0 {
			continue
		}
		pin := int(gpio)
		bit := uint32(1) << pin
		if pin < 10 {
			b.WriteByte(' ')
		}
		b.WriteString(strconv.Itoa(pin))
		b.WriteString("   ")
		if j8 < 10 {
			b.WriteByte(' ')
		}
		b.WriteString(strconv.Itoa(j8))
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
