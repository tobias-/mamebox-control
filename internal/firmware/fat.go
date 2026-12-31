package firmware

// Only FAT32 with 512-byte sectors is supported. Accept a partitioned card
// or a FAT32 volume starting at sector zero. Reject ambiguous partitioning.
type fatVolume struct {
	card                                      blockDevice
	base, total, root                         uint32
	page                                      uint32
	cache                                     sector
	fat, data, clusters, spc, fatSize, copies uint32
}

func (v *fatVolume) valid(c uint32) bool { return c >= 2 && c-2 < v.clusters }

func (v *fatVolume) first(c uint32) uint32 { return v.data + (c-2)*v.spc }

func (v *fatVolume) next(c uint32) uint32 {
	// One sector holds 128 links. Check mirrored FATs on every cache miss.
	page := v.fat + c/128
	if v.page != page {
		var buf sector
		if !v.card.read(page, &v.cache) || (v.copies == 2 && (!v.card.read(page+v.fatSize, &buf) || buf != v.cache)) {
			v.page = 0
			return 0
		}
		v.page = page
	}
	return le.Uint32(v.cache[c%128*4:]) & 0x0fffffff
}

func openFAT(card blockDevice) *fatVolume {
	var b sector
	if !card.read(0, &b) || le.Uint16(b[510:]) != 0xaa55 {
		return nil
	}
	base, limit := uint32(0), ^uint32(0)
	if b[0] != 0xeb && b[0] != 0xe9 || le.Uint16(b[11:]) != 512 {
		for off := 446; off < 510; off += 16 {
			// Some Pi recovery cards mark their FAT32 volume FAT16 LBA.
			// Validate the actual FAT32 parameters below in every case.
			if b[off+4] != 0xb && b[off+4] != 0xc && b[off+4] != 0xe {
				continue
			}
			if base != 0 {
				return nil
			}
			base, limit = le.Uint32(b[off+8:]), le.Uint32(b[off+12:])
			if base == 0 || limit == 0 || base > ^uint32(0)-limit {
				return nil
			}
		}
		if base == 0 || !card.read(base, &b) || le.Uint16(b[510:]) != 0xaa55 {
			return nil
		}
	}
	spc, reserved, copies := uint32(b[13]), uint32(le.Uint16(b[14:])), uint32(b[16])
	total, fatSize := le.Uint32(b[32:]), le.Uint32(b[36:])
	root := le.Uint32(b[44:])
	if le.Uint16(b[11:]) != 512 || spc == 0 || spc > 128 || spc&(spc-1) != 0 || reserved == 0 ||
		(copies != 1 && copies != 2) || le.Uint16(b[17:]) != 0 || le.Uint16(b[22:]) != 0 ||
		le.Uint16(b[42:]) != 0 || total > limit || total <= reserved || fatSize == 0 || fatSize > (total-reserved)/copies {
		return nil
	}
	start := reserved + fatSize*copies
	clusters := (total - start) / spc
	if clusters < 65525 || clusters > 0x0fffffee || (clusters+1)/128 >= fatSize {
		return nil
	}
	v := &fatVolume{card: card, base: base, total: total, root: root, fat: base + reserved, data: base + start, clusters: clusters, spc: spc, fatSize: fatSize, copies: copies}
	if !v.valid(root) {
		return nil
	}
	return v
}
