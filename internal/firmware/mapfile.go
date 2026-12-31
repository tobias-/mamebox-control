package firmware

import (
	"encoding/binary"
	"hash/crc32"

	"github.com/tobias-/mamebox-control/internal/configpb"
	"google.golang.org/protobuf/proto"
)

// The release includes two preallocated sectors. We never allocate clusters,
// edit a directory, or write cmdline.txt. Each generation fits in one sector.
const mapMagic = "MAMEBOX1"

type sector [512]byte

type blockDevice interface {
	read(lba uint32, data *sector) bool
	write(lba uint32, data *sector) bool
}

type pinMap [16]uint8

func (m pinMap) mask() uint32 {
	var used uint32
	for i, pin := range m {
		if pin == 0 && (i == 6 || i == 14) {
			continue
		}
		bit := uint32(1) << pin
		if bit&header == 0 || bit&used != 0 {
			return 0
		}
		used |= bit
	}
	if m[6] == 0 || m[14] == 0 {
		if m[6] != m[14] || used != daughterboard {
			return 0
		}
	}
	return used
}

func (m pinMap) wiring(debounce uint32) wiring {
	mask := m.mask()
	return wiring{pins: m, mask: mask, low: mask, debounce: debounce}
}

type mapFile struct {
	slots   [2]uint32
	current int
	version uint64
	pins    pinMap
	config  *configpb.Settings
}

var le = binary.LittleEndian

// Each sector contains magic, generation, payload length, Settings and CRC32.
const settingsCapacity = 508 - 18

func (f *mapFile) load(card blockDevice) string {
	slots, ok := locateMap(card)
	if !ok {
		return "Cannot find a safe 1024-byte MAMEBOX.CFG on the FAT32 boot volume."
	}
	*f = mapFile{slots: slots, current: -1}
	var data sector
	for i, lba := range slots {
		if !card.read(lba, &data) {
			return "SD read failed."
		}
		if string(data[:8]) != mapMagic {
			continue
		}
		version := le.Uint64(data[8:16])
		var pins pinMap
		cfg := new(configpb.Settings)
		if version == 0 {
			var empty sector
			copy(empty[:], mapMagic)
			if data != empty {
				continue
			}
		} else {
			n := int(le.Uint16(data[16:18]))
			if n == 0 || n > settingsCapacity || le.Uint32(data[508:]) != crc32.ChecksumIEEE(data[:508]) {
				continue
			}
			if err := proto.Unmarshal(data[18:18+n], cfg); err != nil || len(cfg.Pins) != len(pins) {
				continue
			}
			pins = pinMap(cfg.Pins)
			if pins.mask() == 0 {
				continue
			}
		}
		if f.current < 0 || version > f.version {
			f.current, f.version, f.pins, f.config = i, version, pins, cfg
		}
	}
	if f.current < 0 {
		return "MAMEBOX.CFG is invalid. Restore the blank file from the release."
	}
	return ""
}

func saveMap(card blockDevice, pins pinMap) string {
	if pins.mask() == 0 {
		return "Incomplete or invalid mapping."
	}
	var f mapFile
	if reason := f.load(card); reason != "" {
		return reason
	}
	if f.version == ^uint64(0) {
		return "Mapping generation exhausted."
	}
	// Update the decoded message so fields added by newer firmware survive.
	f.config.Pins = pins[:]
	payload, err := proto.Marshal(f.config)
	if err != nil || len(payload) > settingsCapacity {
		return "Cannot encode settings in one MAMEBOX.CFG sector."
	}
	var data, check sector
	lba := f.slots[1-f.current]
	// Do not overwrite an unexpected sector even if the other copy is valid.
	if !card.read(lba, &check) || string(check[:8]) != mapMagic {
		return "Missing MAMEBOX.CFG sector signature. Restore the file from the release."
	}
	copy(data[:], mapMagic)
	le.PutUint64(data[8:], f.version+1)
	le.PutUint16(data[16:18], uint16(len(payload)))
	copy(data[18:508], payload)
	le.PutUint32(data[508:], crc32.ChecksumIEEE(data[:508]))
	if !card.write(lba, &data) || !card.read(lba, &check) || check != data {
		return "SD write or verification failed."
	}
	return ""
}

// Only FAT32 with 512-byte sectors is supported. Accept a partitioned card
// or a FAT32 volume starting at sector zero. Reject ambiguous partitioning.
type fatVolume struct {
	card                                      blockDevice
	fat, data, clusters, spc, fatSize, copies uint32
}

func (v *fatVolume) valid(c uint32) bool { return c >= 2 && c-2 < v.clusters }

func (v *fatVolume) first(c uint32) uint32 { return v.data + (c-2)*v.spc }

func (v *fatVolume) next(c uint32) uint32 {
	var buf sector
	var next uint32
	for i := uint32(0); i < v.copies; i++ {
		if !v.card.read(v.fat+i*v.fatSize+c/128, &buf) {
			return 0
		}
		entry := le.Uint32(buf[c%128*4:]) & 0x0fffffff
		if i != 0 && entry != next {
			return 0
		}
		next = entry
	}
	return next
}

func locateMap(card blockDevice) ([2]uint32, bool) {
	var none [2]uint32
	var b sector
	if !card.read(0, &b) || le.Uint16(b[510:]) != 0xaa55 {
		return none, false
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
				return none, false
			}
			base, limit = le.Uint32(b[off+8:]), le.Uint32(b[off+12:])
			if base == 0 || limit == 0 || base > ^uint32(0)-limit {
				return none, false
			}
		}
		if base == 0 || !card.read(base, &b) || le.Uint16(b[510:]) != 0xaa55 {
			return none, false
		}
	}
	spc, reserved, copies := uint32(b[13]), uint32(le.Uint16(b[14:])), uint32(b[16])
	total, fatSize := le.Uint32(b[32:]), le.Uint32(b[36:])
	root := le.Uint32(b[44:])
	if le.Uint16(b[11:]) != 512 || spc == 0 || spc > 128 || spc&(spc-1) != 0 || reserved == 0 ||
		(copies != 1 && copies != 2) || le.Uint16(b[17:]) != 0 || le.Uint16(b[22:]) != 0 ||
		le.Uint16(b[42:]) != 0 || total > limit || total <= reserved || fatSize == 0 || fatSize > (total-reserved)/copies {
		return none, false
	}
	start := reserved + fatSize*copies
	clusters := (total - start) / spc
	if clusters < 65525 || clusters > 0x0fffffee || (clusters+1)/128 >= fatSize {
		return none, false
	}
	v := fatVolume{card, base + reserved, base + start, clusters, spc, fatSize, copies}
	// Bound traversal even on cyclic or corrupted root directories.
	for scanned := 0; v.valid(root) && scanned < 256; root = v.next(root) {
		for i := uint32(0); i < spc && scanned < 256; i++ {
			if !card.read(v.first(root)+i, &b) {
				return none, false
			}
			scanned++
			for off := 0; off < len(b); off += 32 {
				e := b[off : off+32]
				if e[0] == 0 {
					return none, false
				}
				if string(e[:11]) != "MAMEBOX CFG" {
					continue
				}
				if e[11]&0x19 != 0 || le.Uint32(e[28:]) != 1024 {
					return none, false
				}
				first := uint32(le.Uint16(e[20:]))<<16 | uint32(le.Uint16(e[26:]))
				if !v.valid(first) || first == root {
					return none, false
				}
				second := v.first(first) + 1
				last := first
				if spc == 1 {
					last = v.next(first)
					if !v.valid(last) || last == first || last == root {
						return none, false
					}
					second = v.first(last)
				}
				if v.next(last) < 0x0ffffff8 {
					return none, false
				}
				return [2]uint32{v.first(first), second}, true
			}
		}
	}
	return none, false
}
