package firmware

import "github.com/soypat/lfs"

const cardTag = "MAMEBOX-SD-v1"
const settingsName = "MAMEBOX.CFG"

// Only cards explicitly prepared by the flasher opt into MBR writes.
// An existing partition is never reformatted, even after a mount error.
func prepareCard(card blockDevice) (blockDevice, string) {
	var m, b sector
	if !card.read(0, &m) {
		return nil, "Cannot read SD layout."
	}
	if string(m[:len(cardTag)]) != cardTag {
		return card, ""
	}
	if le.Uint16(m[510:]) != 0xaa55 || m[450] != 0x0c ||
		le.Uint32(m[454:]) != bootStart || le.Uint32(m[458:]) != bootCount ||
		[32]byte(m[478:]) != [32]byte{} ||
		!card.read(bootStart, &b) || le.Uint16(b[510:]) != 0xaa55 ||
		le.Uint16(b[11:]) != pageBytes || le.Uint16(b[19:]) != 0 ||
		le.Uint32(b[32:]) != bootCount || string(b[82:90]) != "FAT32   " ||
		!card.read(dataStart+dataCount-1, &b) {
		return nil, "Unexpected SD layout or insufficient space. Settings disabled."
	}
	var entry [16]byte
	entry[4] = 0xda // Non-filesystem data from the host's perspective.
	le.PutUint32(entry[8:], dataStart)
	le.PutUint32(entry[12:], dataCount)
	found := [16]byte(m[462:])
	fresh := found == [16]byte{}
	if (fresh && m[32] != 1) || (!fresh && found != entry) {
		return nil, "Unexpected second partition. Settings disabled."
	}
	v := &volume{card: card}
	if fresh {
		var formatter lfs.Formatter
		if formatter.Format(v, pageBytes, eraseSize, dataCount*pageBytes/eraseSize, lfs.FormatParams{}) != nil {
			return nil, "LittleFS format failed."
		}
	}
	if v.fs.Mount(v, pageBytes, eraseSize, lfs.ModeRW) != nil {
		return nil, "LittleFS mount failed. Check the card before retrying."
	}
	if fresh {
		if !v.initialize() {
			return nil, "Cannot initialize LittleFS settings."
		}
		// Publish only after the filesystem and both slots are durable.
		// A reset before publication can safely retry the unused region.
		if !card.read(0, &b) || b != m {
			return nil, "SD layout changed."
		}
		m[32] = 0 // Consume the one-time provisioning flag.
		copy(m[462:], entry[:])
		if !card.write(0, &m) || !card.read(0, &b) || b != m {
			return nil, "Cannot verify SD partition table."
		}
	}
	return v, ""
}

func (v *volume) initialize() bool {
	var file lfs.File
	if v.fs.OpenFile(&file, settingsName, lfs.Create|lfs.Excl|lfs.WriteOnly) != nil {
		return false
	}
	var initial [2 * pageBytes]byte
	copy(initial[:], mapMagic)
	copy(initial[pageBytes:], mapMagic)
	n, err := file.Write(initial[:])
	return file.Close() == nil && err == nil && n == len(initial)
}

// Present the existing settings codec with two logical slots in one file.
func (v *volume) slot(index uint32, data *sector, write bool) bool {
	if index > 1 {
		return false
	}
	var file lfs.File
	mode := lfs.ReadOnly
	if write {
		mode = lfs.ReadWrite
	}
	if v.fs.OpenFile(&file, settingsName, mode) != nil {
		return false
	}
	var n int
	var err error
	if write {
		n, err = file.WriteAt(data[:], int64(index)*pageBytes)
	} else {
		n, err = file.ReadAt(data[:], int64(index)*pageBytes)
	}
	return file.Close() == nil && err == nil && n == pageBytes
}

func (v *volume) read(index uint32, data *sector) bool  { return v.slot(index, data, false) }
func (v *volume) write(index uint32, data *sector) bool { return v.slot(index, data, true) }
