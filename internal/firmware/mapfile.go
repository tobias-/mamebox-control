package firmware

import (
	"encoding/binary"
	"hash/crc32"

	"github.com/tobias-/mamebox-control/internal/configpb"
	"google.golang.org/protobuf/proto"
)

// Each generation fits in one sector on both LittleFS and legacy FAT cards.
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

// Keep partition addresses out of the settings codec.
type mapStore interface {
	readSettings(*[2]sector) (int, bool)
	replaceSettings(current int, data *sector) string
}

type mapFile struct {
	current int
	version uint64
	pins    pinMap
	config  *configpb.Settings
}

var le = binary.LittleEndian

// Each sector contains magic, generation, payload length, Settings and CRC32.
const settingsCapacity = 508 - 18

func (f *mapFile) load(file mapStore) string {
	var records [2]sector
	n, ok := file.readSettings(&records)
	if !ok {
		return "SD read failed."
	}
	*f = newest(records[:n])
	if f.current < 0 {
		return "MAMEBOX.CFG is invalid."
	}
	return ""
}

// Older LittleFS and FAT installations used two generations in one file.
func newest(records []sector) mapFile {
	f := mapFile{current: -1}
	for i := range records {
		candidate, ok := decodeSlot(&records[i])
		if ok && (f.current < 0 || candidate.version > f.version) {
			f = candidate
			f.current = i
		}
	}
	return f
}

// First-boot import and normal loads accept exactly the same generations.
func decodeSlot(data *sector) (mapFile, bool) {
	if string(data[:8]) != mapMagic {
		return mapFile{}, false
	}
	f := mapFile{version: le.Uint64(data[8:16]), config: new(configpb.Settings)}
	if f.version == 0 {
		var empty sector
		copy(empty[:], mapMagic)
		return f, *data == empty
	}
	n := int(le.Uint16(data[16:18]))
	if n == 0 || n > settingsCapacity || le.Uint32(data[508:]) != crc32.ChecksumIEEE(data[:508]) {
		return mapFile{}, false
	}
	if err := proto.Unmarshal(data[18:18+n], f.config); err != nil || len(f.config.Pins) != len(f.pins) {
		return mapFile{}, false
	}
	f.pins = pinMap(f.config.Pins)
	return f, f.pins.mask() != 0
}

func saveMap(file mapStore, pins pinMap) string {
	if pins.mask() == 0 {
		return "Incomplete or invalid mapping."
	}
	var f mapFile
	if reason := f.load(file); reason != "" {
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
	var data sector
	copy(data[:], mapMagic)
	le.PutUint64(data[8:], f.version+1)
	le.PutUint16(data[16:18], uint16(len(payload)))
	copy(data[18:508], payload)
	le.PutUint32(data[508:], crc32.ChecksumIEEE(data[:508]))
	return file.replaceSettings(f.current, &data)
}

// Legacy cards keep the two sectors preallocated in the boot volume.
type fatMap struct {
	card  blockDevice
	slots [2]uint32
}

func (f fatMap) readSettings(records *[2]sector) (int, bool) {
	return 2, f.card.read(f.slots[0], &records[0]) && f.card.read(f.slots[1], &records[1])
}

func (f fatMap) replaceSettings(current int, data *sector) string {
	slots, ok := locateMap(f.card)
	var check sector
	lba := f.slots[1-current]
	if !ok || slots != f.slots || !f.card.read(lba, &check) || string(check[:8]) != mapMagic {
		return "Missing MAMEBOX.CFG sector signature."
	}
	if !f.card.write(lba, data) || !f.card.read(lba, &check) || check != *data {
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

// A zero pair with ok=true means the directory was readable but the
// optional migration file was absent.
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
	if !v.valid(root) {
		return none, false
	}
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
					return none, true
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
	return none, root >= 0x0ffffff8
}
