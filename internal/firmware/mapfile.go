//go:build !bootselector

package firmware

import (
	"hash/crc32"

	"github.com/tobias-/mamebox-control/internal/configpb"
	"google.golang.org/protobuf/proto"
)

// Each generation fits in one sector on both LittleFS and legacy FAT cards.
const mapMagic = "MAMEBOX1"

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
	if err := proto.Unmarshal(data[18:18+n], f.config); err != nil || !f.readPins() {
		return mapFile{}, false
	}
	return f, f.pins.mask() != 0
}

// Keep the positional layout confined to the boundary with the scanner.
func controlFields(p *configpb.PlayerControls) [8]*uint32 {
	return [8]*uint32{&p.Up, &p.Down, &p.Left, &p.Right, &p.Button_1, &p.Button_2, &p.Button_3, &p.Start}
}

func (f *mapFile) readPins() bool {
	c := f.config
	if c.ControlsGeneration > f.version {
		return false
	}
	// A rollback can change the legacy field while retaining stale named fields.
	legacy := c.Player_1 == nil && c.Player_2 == nil && c.ControlsGeneration == 0
	if legacy || (c.ControlsGeneration != 0 && c.ControlsGeneration < f.version) {
		if len(c.Pins) != len(f.pins) {
			return false
		}
		f.pins = pinMap(c.Pins)
		return true
	}
	for player, p := range [...]*configpb.PlayerControls{c.Player_1, c.Player_2} {
		if p == nil {
			return false
		}
		for i, pin := range controlFields(p) {
			if *pin > 27 { // Reject overflow before narrowing to uint8.
				return false
			}
			f.pins[player*8+i] = uint8(*pin)
		}
	}
	return true
}

func (f *mapFile) setPins(pins pinMap) {
	c := f.config
	// Reuse both messages so unknown fields survive at every level.
	if c.Player_1 == nil {
		c.Player_1 = new(configpb.PlayerControls)
	}
	if c.Player_2 == nil {
		c.Player_2 = new(configpb.PlayerControls)
	}
	for player, p := range [...]*configpb.PlayerControls{c.Player_1, c.Player_2} {
		for i, pin := range controlFields(p) {
			*pin = uint32(pins[player*8+i])
		}
	}
	c.ControlsGeneration = f.version + 1
	c.Pins = pins[:]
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
	f.setPins(pins)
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

// A zero pair with ok=true means the directory was readable but the
// optional migration file was absent.
func locateMap(card blockDevice) ([2]uint32, bool) {
	var none [2]uint32
	v := openFAT(card)
	if v == nil {
		return none, false
	}
	root, spc := v.root, v.spc
	var b sector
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

func (v *volume) readSettings(records *[2]sector) (int, bool) {
	var raw [2 * pageBytes]byte
	n, ok := v.readSmall(settingsName, raw[:])
	if !ok || (n != pageBytes && n != len(raw)) {
		return 0, false
	}
	records[0] = sector(raw[:])
	if n == len(raw) {
		records[1] = sector(raw[pageBytes:])
		i := newest(records[:]).current
		if i < 0 || !v.atomicWrite(configTemp, settingsName, records[i][:]) {
			return 0, false
		}
		records[0] = records[i]
	}
	return 1, true
}

func (v *volume) replaceSettings(_ int, data *sector) string {
	if !v.atomicWrite(configTemp, settingsName, data[:]) {
		return "LittleFS write or verification failed."
	}
	return ""
}
