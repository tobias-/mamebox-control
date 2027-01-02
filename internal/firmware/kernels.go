package firmware

import (
	"bytes"

	"github.com/tobias-/mamebox-control/internal/firmwareimage"
)

// The release preallocates each FAT file. Its first byte is the actual
// kernel's first byte. The sealed header carries the logical size and the
// last sector identifies the reservation even after an interrupted write.
const slotBytes = 16 << 20

func (s slot) shortName() string {
	return [...]string{"", "KERNEL_AIMG", "KERNEL_BIMG", "KERNEL_CIMG"}[s]
}

type fatWalk struct {
	*fatVolume
	seen []bool
}

// The 64 MiB FAT32 boot volume has one sector per cluster. Resolve the
// actual links, including fragmented files. Claim every visited cluster
// once so cycles and cross-linked files fail before the first write.
func (w *fatWalk) chain(c uint32, collect bool) ([]uint32, bool) {
	if !w.valid(c) {
		return nil, false
	}
	var sectors []uint32
	for w.valid(c) {
		if w.seen[c] {
			return nil, false
		}
		w.seen[c] = true
		if collect {
			sectors = append(sectors, w.first(c))
		}
		c = w.next(c)
	}
	return sectors, c >= 0x0ffffff8 && c <= 0x0fffffff
}

// Only the named, marked reservation may be written. Check all other
// files and subdirectories for overlap on installation. At boot, follow
// just the root and selected file so a damaged spare needn't prevent boot.
func (v *volume) kernelSectors(id slot, writing bool) []uint32 {
	f := openFAT(v.card)
	if f == nil || f.base == 0 || f.base+bootCount != v.start || f.total != bootCount ||
		f.spc != 1 || id < slotA || id > slotC {
		return nil
	}
	w := fatWalk{f, make([]bool, f.clusters+2)}
	dirs := []uint32{f.root}
	var result []uint32
	var b sector
	for i := 0; i < len(dirs); i++ {
		dir, ok := w.chain(dirs[i], true)
		if !ok || len(dir) == 0 {
			return nil
		}
	entries:
		for _, lba := range dir {
			if !v.card.read(lba, &b) {
				return nil
			}
			for off := 0; off < len(b); off += 32 {
				e := b[off : off+32]
				if e[0] == 0 {
					break entries
				}
				if e[0] == 0xe5 || e[11]&8 != 0 || e[0] == '.' {
					continue
				}
				first := uint32(le.Uint16(e[20:]))<<16 | uint32(le.Uint16(e[26:]))
				target := i == 0 && string(e[:11]) == id.shortName()
				if target {
					if result != nil || e[11]&0x11 != 0 || le.Uint32(e[28:]) != slotBytes {
						return nil
					}
					result, ok = w.chain(first, true)
					if !ok || len(result) != slotBytes/pageBytes {
						return nil
					}
				} else if writing {
					if e[11]&0x10 != 0 {
						if len(dirs) >= int(f.clusters) {
							return nil
						}
						dirs = append(dirs, first)
					} else if first != 0 {
						if _, ok := w.chain(first, false); !ok {
							return nil
						}
					}
				}
			}
		}
	}
	if len(result) == 0 || !v.card.read(result[len(result)-1], &b) || string(b[:11]) != id.shortName() {
		return nil
	}
	return result[:len(result)-1]
}

func (v *volume) readKernel(id slot) []byte {
	sectors := v.kernelSectors(id, false)
	var first sector
	if len(sectors) == 0 || !v.card.read(sectors[0], &first) {
		return nil
	}
	size := firmwareimage.Size(first[:])
	if size == 0 || size > len(sectors)*pageBytes {
		return nil
	}
	img := make([]byte, size)
	copy(img, first[:])
	if !v.kernelData(sectors[1:], img[pageBytes:], false, false) {
		return nil
	}
	if !firmwareimage.Valid(img, v.poll) {
		return nil
	}
	return img
}

// Write only data sectors of the spare, never the FAT, directory entries,
// selector or either retained generation. Write the header last,
// then compare the entire logical file with the verified bytes in RAM.
func (v *volume) copyKernel(id slot, img []byte) bool {
	sectors := v.kernelSectors(id, true)
	if len(img) == 0 || len(img) > len(sectors)*pageBytes {
		return false
	}
	if len(img) < pageBytes || !v.kernelData(sectors[1:], img[pageBytes:], true, false) {
		return false
	}
	var b sector
	copy(b[:], img)
	return v.card.write(sectors[0], &b) && v.kernelData(sectors, img, false, true)
}

func (v *volume) kernelData(sectors []uint32, img []byte, write, verify bool) bool {
	scratch := make([]byte, maxBlocks*pageBytes)
	for len(img) > 0 {
		count := runLength(sectors, len(img))
		buf := scratch[:count*pageBytes]
		n := min(len(buf), len(img))
		if write {
			copy(buf, img[:n])
			clear(buf[n:])
		}
		if !transferBlocks(v.card, sectors[0], buf, write) {
			return false
		}
		if verify {
			if !bytes.Equal(buf[:n], img[:n]) {
				return false
			}
		} else if !write {
			copy(img, buf[:n])
		}
		img, sectors = img[n:], sectors[count:]
	}
	return true
}
