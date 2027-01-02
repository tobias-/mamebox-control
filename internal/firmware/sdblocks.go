package firmware

const maxBlocks = 32

type blockTransfer interface {
	transfer(lba uint32, data []byte, write bool) bool
}

func sdRequest(lba uint32, size int, write, highCapacity bool) (cmd, arg, mode uint32, ok bool) {
	if size <= 0 || size%pageBytes != 0 || size > maxBlocks*pageBytes {
		return 0, 0, 0, false
	}
	limit := ^uint32(0)
	arg = lba
	if !highCapacity {
		limit /= pageBytes
		arg *= pageBytes
	}
	if lba > limit-uint32(size/pageBytes-1) {
		return 0, 0, 0, false
	}
	cmd, mode = 17, 1<<4
	if write {
		cmd, mode = 24, 0
	}
	if size > pageBytes {
		// CMD18 or CMD25
		cmd++
		// Multi-block, automatic CMD12, block counter.
		mode |= 1<<5 | 1<<2 | 1<<1
	}
	return cmd, arg, mode, true
}

// Limit transfers to consecutive sectors in the validated FAT chain.
func runLength(sectors []uint32, size int) int {
	n := 1
	for n < min(len(sectors), maxBlocks, (size+pageBytes-1)/pageBytes) && sectors[n] == sectors[n-1]+1 {
		n++
	}
	return n
}

func transferBlocks(card blockDevice, lba uint32, buf []byte, write bool) bool {
	if len(buf) > pageBytes {
		if device, ok := card.(blockTransfer); ok {
			return device.transfer(lba, buf, write)
		}
	}
	for len(buf) > 0 {
		b := (*sector)(buf)
		if write {
			if !card.write(lba, b) {
				return false
			}
		} else if !card.read(lba, b) {
			return false
		}
		buf = buf[pageBytes:]
		lba++
	}
	return true
}
